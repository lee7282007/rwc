package timeline

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

func TestRefreshSourcesWritesTheFiveLocalSources(t *testing.T) {
	fx := newTLFixture(t)
	fx.refresh(false) // nothing yet: the WeChat media rows ("0:0") are the first write
	for _, c := range []struct{ source, state, note string }{
		{SourcePhoto, SourceEmpty, ""}, {SourceTranscript, SourceEmpty, ""}, {SourceRecording, SourceEmpty, ""},
		{SourceCalendar, SourceEmpty, ""}, {SourcePeople, SourceOK, ""},
	} {
		if r, ok := fx.source(c.source); !ok || r.State != c.state || r.Note != c.note || r.FirstDay != "" || r.SyncedAt != 0 {
			t.Errorf("empty node: %s = %+v, %v; want %s", c.source, r, ok, c.state)
		}
	}
	if r, ok := fx.source(SourceWechat); !ok || r != (sourceRow{Source: SourceWechat, State: SourceEmpty}) {
		t.Errorf("empty node: wechat = %+v, %v; want empty (a store without messages)", r, ok)
	}

	fx.addPhoto("v1", fx.local("2025-09-01 10:00"), photoVideo())
	fx.addPhoto("p2", fx.local("2025-09-03 10:00"))
	if err := fx.db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "v1", Status: model.TranscriptDone, Text: "大家好", DurationMs: 4000}); err != nil {
		t.Fatal(err)
	}
	if err := fx.db.CreateRecording(&model.Recording{ID: "r1", Title: "周会", RelPath: "2025/r1.m4a", Size: 1, DurationMs: 19000,
		RecordedAt: fx.local("2025-09-02 14:00"), Checksum: "r1", OwnerUserID: fixtureOwner}); err != nil {
		t.Fatal(err)
	}
	synced := time.Date(2026, 10, 8, 14, 10, 0, 0, time.UTC)
	if _, _, err := fx.users.SaveEvents(fixtureOwner, "dev1", []personal.EventItem{{Key: "e1", FP: "f1", Title: "测试日程",
		AllDay: true, StartDate: "2025-08-30", EndDate: "2025-08-31"}}, synced); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.users.ApplyManifest(personal.KindCalendar, fixtureOwner, "dev1", []personal.ManifestItem{{Key: "e1", FP: "f1"}}, synced); err != nil {
		t.Fatal(err)
	}
	fx.people.progress = PeopleProgress{Available: true, Enabled: true, Done: 1234, Total: 5678}
	fx.refresh(false)

	photos, err := fx.db.LibraryPhotos()
	if err != nil {
		t.Fatal(err)
	}
	var photoSynced int64
	for _, p := range photos {
		photoSynced = max(photoSynced, p.CreatedAt.Unix())
	}
	stats, err := fx.db.TranscriptStats()
	if err != nil || len(stats) != 1 {
		t.Fatalf("TranscriptStats = %v, %v", stats, err)
	}
	recs, err := fx.db.ListRecordings(fixtureOwner)
	if err != nil || len(recs) != 1 {
		t.Fatalf("ListRecordings = %v, %v", recs, err)
	}
	want := map[string]sourceRow{
		SourcePhoto:      {Source: SourcePhoto, State: SourceOK, FirstDay: "2025-09-01", LastDay: "2025-09-03", SyncedAt: photoSynced},
		SourceTranscript: {Source: SourceTranscript, State: SourceOK, FirstDay: "2025-09-01", LastDay: "2025-09-01", SyncedAt: stats[0].UpdatedAt.Unix()},
		SourceRecording:  {Source: SourceRecording, State: SourceOK, FirstDay: "2025-09-02", LastDay: "2025-09-02", SyncedAt: recs[0].CreatedAt.Unix()},
		SourceCalendar:   {Source: SourceCalendar, State: SourceOK, FirstDay: "2025-08-30", LastDay: "2025-08-31", SyncedAt: synced.Unix()},
		SourcePeople:     {Source: SourcePeople, State: SourceOK, Note: "人物识别进行中（1,234/5,678）"},
	}
	for source, w := range want {
		if r, _ := fx.source(source); r != w {
			t.Errorf("%s = %+v\nwant %+v", source, r, w)
		}
	}
	if photoSynced == 0 || want[SourceTranscript].SyncedAt == 0 || want[SourceRecording].SyncedAt == 0 {
		t.Fatal("a synced_at read back as zero")
	}

	// A failed read keeps the row and says error; RefreshSources alone writes nothing new.
	gen := fx.idx.Gen()
	if err := fx.b.RefreshSources(); err != nil || fx.idx.Gen() != gen {
		t.Errorf("RefreshSources with nothing new: %v, Gen %d → %d; want no write", err, gen, fx.idx.Gen())
	}
	fx.main.fail["ListRecordings"] = errors.New("database is locked")
	if _, err := fx.b.RefreshPhotos(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	failed := want[SourceRecording]
	failed.State = SourceError
	if r, _ := fx.source(SourceRecording); r != failed {
		t.Errorf("recording while failing = %+v, want %+v", r, failed)
	}

	// People off, and no people store at all.
	fx.people.progress = PeopleProgress{}
	if err := fx.b.RefreshSources(); err != nil {
		t.Fatal(err)
	}
	if r, _ := fx.source(SourcePeople); r.State != SourceOff || r.Note != "人物识别已关闭" {
		t.Errorf("people off = %+v", r)
	}
	cfg := fx.cfg
	cfg.Users, cfg.People = nil, nil
	if err := NewBuilder(cfg).RefreshSources(); err != nil {
		t.Fatal(err)
	}
	if r, _ := fx.source(SourceCalendar); r.State != SourceOff || r.SyncedAt != synced.Unix() {
		t.Errorf("calendar without a people store = %+v; want off, synced_at kept", r)
	}
}

func TestRefreshLogsNoNamesIdsOrText(t *testing.T) {
	fx := newTLFixture(t)
	logs := fx.captureLog()
	at := fx.local("2025-04-03 09:00")
	fx.addPhoto("测试妈妈的照片", at, photoChecksum("sha-marker"))
	fx.people.byPhoto = map[string][]string{"测试妈妈的照片": {"测试妈妈"}}
	if _, err := fx.wc.InsertMessages([]wechat.Message{{ChatID: "marker@chatroom", LocalID: 1, Sender: "wxid_test_marker",
		SentAt: at, Kind: "image", Text: "标记关键词"}}); err != nil {
		t.Fatal(err)
	}
	if err := fx.wc.LinkMessageMedia("marker@chatroom", 1, "sha-marker", "file_key"); err != nil {
		t.Fatal(err)
	}
	fx.refresh(true)
	fx.people.err = errors.New("people view busy")
	fx.main.fail["TranscriptStats"] = errors.New("database is locked")
	fx.places.err = errors.New("library index busy")
	fx.addPhoto("测试妈妈的第二张", at.Add(time.Hour))
	fx.refresh(true)
	fx.main.fail["LibraryPhotos"] = errors.New("database is locked")
	if _, err := fx.b.RefreshPhotos(context.Background(), false); err == nil {
		t.Fatal("want the photo list error")
	}
	out := logs.String()
	for _, line := range []string{"timeline: refresh: people: ", "timeline: refresh: transcript: ", "timeline: refresh: places: ",
		"timeline: refresh: photo: "} {
		if !strings.Contains(out, line) {
			t.Errorf("log lacks %q:\n%s", line, out)
		}
	}
	for _, marker := range []string{"测试妈妈", "wxid_test_marker", "marker@chatroom", "标记关键词"} {
		if strings.Contains(out, marker) {
			t.Errorf("log holds %q:\n%s", marker, out)
		}
	}
}

func TestRefreshSourcesWritesTheWechatRow(t *testing.T) {
	fx := newTLFixture(t)
	if err := fx.b.RefreshSources(); err != nil {
		t.Fatal(err)
	}
	if r, _ := fx.source(SourceWechat); r != (sourceRow{Source: SourceWechat, State: SourceEmpty}) {
		t.Errorf("a store without messages: %+v, want empty", r)
	}
	synced := fx.local("2026-10-09 09:00")
	fx.wx.LastRunAt = synced
	fx.addMessage("wxid_test_mom", 1, "wxid_test_mom", fx.local("2026-09-15 10:00"), "text")
	fx.addMessage("1001@chatroom", 1, "wxid_test_aunt", fx.local("2026-09-20 10:00"), "text")
	if err := fx.b.BuildWechat(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	ok := sourceRow{Source: SourceWechat, State: SourceOK, FirstDay: "2026-09-15", LastDay: "2026-09-20", SyncedAt: synced.Unix()}
	if r, _ := fx.source(SourceWechat); r != ok {
		t.Fatalf("after the build: %+v, want %+v", r, ok)
	}

	// Before the syncer's first pass in this process, synced_at stays.
	fx.wx.LastRunAt = time.Time{}
	gen := fx.idx.Gen()
	if err := fx.b.RefreshSources(); err != nil || fx.idx.Gen() != gen {
		t.Errorf("no sync pass yet: %v, Gen %d → %d; want no write", err, gen, fx.idx.Gen())
	}

	// Still starting: the stored row as it is, so the first seconds after a
	// boot do not read as "not running" (contract §7.9).
	fx.wx = WechatState{On: true, Starting: true}
	if err := fx.b.RefreshSources(); err != nil {
		t.Fatal(err)
	}
	if r, _ := fx.source(SourceWechat); r != ok {
		t.Errorf("starting: %+v, want the stored row %+v", r, ok)
	}

	// Off, or a failed start: off, the rest kept; starting again keeps off.
	off := ok
	off.State = SourceOff
	for _, st := range []WechatState{{}, {On: true}, {On: true, Starting: true}} {
		fx.wx = st
		if err := fx.b.RefreshSources(); err != nil {
			t.Fatal(err)
		}
		if r, _ := fx.source(SourceWechat); r != off {
			t.Errorf("%+v: %+v, want %+v", st, r, off)
		}
	}

	// A failing store read turns the row to error until a read works again.
	broken, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	broken.Close()
	fx.wx = WechatState{On: true, Store: broken, LastRunAt: synced}
	if _, err := fx.b.ReconcileWechat(context.Background()); err == nil {
		t.Fatal("ReconcileWechat on a closed store: want an error")
	}
	failed := ok
	failed.State = SourceError
	if r, _ := fx.source(SourceWechat); r != failed {
		t.Errorf("after a failed read: %+v, want %+v", r, failed)
	}
	fx.wx = WechatState{On: true, Store: fx.wc, LastRunAt: synced}
	if _, err := fx.b.ReconcileWechat(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r, _ := fx.source(SourceWechat); r != ok {
		t.Errorf("after a read worked again: %+v, want %+v", r, ok)
	}
}

// WeChat still starting on an index without a wechat row: no row is
// written. Off would read as 本机没有记录 while the store may hold years.
func TestRefreshSourcesWritesNoWechatRowWhileStartingWithNoneStored(t *testing.T) {
	fx := newTLFixture(t)
	fx.wx = WechatState{On: true, Starting: true}
	if err := fx.b.RefreshSources(); err != nil {
		t.Fatal(err)
	}
	if r, ok := fx.source(SourceWechat); ok {
		t.Errorf("starting, nothing stored: %+v; want no wechat row", r)
	}
	if r, ok := fx.source(SourcePhoto); !ok || r.State != SourceEmpty {
		t.Errorf("photo = %+v, %v; want the other rows written", r, ok)
	}
}

// A refresh that changes no day still brings every sources row up to date
// (contract §7.7 step 9, §7.9): 人物识别's progress, 人物识别 turned off
// before its first grouping, WeChat switched off or its start failed, and a
// calendar sync that changed no event.
func TestRefreshRewritesASourceRowWhoseStateMovedWithoutADay(t *testing.T) {
	fx := newTLFixture(t)
	fx.addPhoto("p1", fx.local("2026-09-12 10:00"))
	fx.addMessage("wxid_test_mom", 1, "wxid_test_mom", fx.local("2026-09-15 10:00"), "text")
	synced := fx.local("2026-10-09 09:00")
	fx.wx.LastRunAt = synced
	calSync := time.Date(2026, 10, 8, 14, 10, 0, 0, time.UTC)
	if _, _, err := fx.users.SaveEvents(fixtureOwner, "dev1", []personal.EventItem{{Key: "e1", FP: "f1", Title: "测试日程",
		AllDay: true, StartDate: "2026-09-20", EndDate: "2026-09-20"}}, calSync); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.users.ApplyManifest(personal.KindCalendar, fixtureOwner, "dev1", []personal.ManifestItem{{Key: "e1", FP: "f1"}}, calSync); err != nil {
		t.Fatal(err)
	}
	fx.refresh(true)
	if err := fx.b.BuildWechat(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	wxOK := sourceRow{Source: SourceWechat, State: SourceOK, FirstDay: "2026-09-15", LastDay: "2026-09-15", SyncedAt: synced.Unix()}
	if r, _ := fx.source(SourceWechat); r != wxOK {
		t.Fatalf("after the build: %+v, want %+v", r, wxOK)
	}
	still := func(what string) {
		t.Helper()
		if rep := fx.refresh(false); rep.ChangedDays != 0 || rep.TripsRebuilt || rep.MediaRebuilt || rep.PeopleCleared {
			t.Fatalf("%s: %+v; want no day changed", what, rep)
		}
	}

	fx.people.progress = PeopleProgress{Available: true, Enabled: true, Done: 1, Total: 10}
	still("grouping")
	if r, _ := fx.source(SourcePeople); r != (sourceRow{Source: SourcePeople, State: SourceOK, Note: "人物识别进行中（1/10）"}) {
		t.Errorf("people while grouping = %+v", r)
	}
	fx.people.progress = PeopleProgress{}
	still("people off")
	if r, _ := fx.source(SourcePeople); r != (sourceRow{Source: SourcePeople, State: SourceOff, Note: "人物识别已关闭"}) {
		t.Errorf("people turned off = %+v", r)
	}

	wxOff := wxOK
	wxOff.State = SourceOff
	for _, st := range []WechatState{{}, {On: true}} {
		fx.wx = st
		still(fmt.Sprintf("WeChat %+v", st))
		if r, _ := fx.source(SourceWechat); r != wxOff {
			t.Errorf("WeChat %+v: %+v, want %+v", st, r, wxOff)
		}
		fx.wx = WechatState{On: true, Store: fx.wc, LastRunAt: synced}
		still("WeChat up again")
		if r, _ := fx.source(SourceWechat); r != wxOK {
			t.Errorf("WeChat up again: %+v, want %+v", r, wxOK)
		}
	}

	later := calSync.Add(time.Hour)
	if _, err := fx.users.ApplyManifest(personal.KindCalendar, fixtureOwner, "dev1", []personal.ManifestItem{{Key: "e1", FP: "f1"}}, later); err != nil {
		t.Fatal(err)
	}
	still("calendar sync")
	if r, _ := fx.source(SourceCalendar); r.State != SourceOK || r.SyncedAt != later.Unix() {
		t.Errorf("calendar after a sync with no new event = %+v, want ok synced at %d", r, later.Unix())
	}
}

// A refresh that finds nothing new writes nothing, though the WeChat
// syncer has passed since: while a store is up the Service reads LastRunAt
// live (contract §7.9), so an idle node's PhotoTick leaves the index (and
// its snapshot) alone, and the stored synced_at waits for a real write.
func TestAnIdleRefreshWritesNothing(t *testing.T) {
	fx := newTLFixture(t)
	fx.addPhoto("p1", fx.local("2026-09-12 10:00"))
	fx.addMessage("wxid_test_mom", 1, "wxid_test_mom", fx.local("2026-09-15 10:00"), "text")
	first := fx.local("2026-10-09 09:00")
	fx.wx.LastRunAt = first
	fx.refresh(true)
	if err := fx.b.BuildWechat(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	fx.refresh(false)
	gen := fx.idx.Gen()
	fx.wx.LastRunAt = first.Add(3 * time.Minute)
	if rep := fx.refresh(false); rep.ChangedDays != 0 || fx.idx.Gen() != gen {
		t.Fatalf("an idle refresh after a sync pass = %+v, Gen %d → %d; want no write", rep, gen, fx.idx.Gen())
	}
	if r, _ := fx.source(SourceWechat); r.SyncedAt != first.Unix() {
		t.Errorf("wechat synced_at = %d, want the stored %d", r.SyncedAt, first.Unix())
	}

	// A write of the wechat row for another reason takes the new synced_at.
	fx.addMessage("wxid_test_mom", 2, "wxid_test_mom", fx.local("2026-09-16 10:00"), "text")
	if _, err := fx.b.ReconcileWechat(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r, _ := fx.source(SourceWechat); r.SyncedAt != fx.wx.LastRunAt.Unix() || r.LastDay != "2026-09-16" {
		t.Errorf("after a reconcile = %+v, want synced_at %d and last day 2026-09-16", r, fx.wx.LastRunAt.Unix())
	}
}

// An apply ends with every sources row, not only the wechat one: a
// 人物识别 progress that moved since the last photo refresh shows at once.
func TestApplyWechatChangesBringsEverySourceRowUpToDate(t *testing.T) {
	fx := newTLFixture(t)
	fx.addMessage("wxid_test_mom", 1, "wxid_test_mom", fx.local("2026-09-15 10:00"), "text")
	fx.refresh(true)
	if err := fx.b.BuildWechat(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	fx.people.progress = PeopleProgress{Available: true, Enabled: true, Done: 2, Total: 10}
	at := fx.local("2026-09-16 10:00")
	fx.addMessage("wxid_test_mom", 2, "wxid_test_mom", at, "text")
	if err := fx.b.ApplyWechatChanges(context.Background(), []wechat.Change{{ChatID: "wxid_test_mom", MinAt: at.Unix(), MaxAt: at.Unix()}}); err != nil {
		t.Fatal(err)
	}
	if r, _ := fx.source(SourceWechat); r.State != SourceOK || r.LastDay != "2026-09-16" {
		t.Errorf("wechat row after the apply = %+v, want ok to 2026-09-16", r)
	}
	if r, _ := fx.source(SourcePeople); r.Note != "人物识别进行中（2/10）" {
		t.Errorf("people row after the apply = %+v, want the progress 2/10", r)
	}
}
