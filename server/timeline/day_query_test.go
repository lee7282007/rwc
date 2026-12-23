package timeline

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/wechat"
)

func dqKinds(es []Entry) []string {
	out := []string{}
	for _, e := range es {
		out = append(out, e.Kind)
	}
	return out
}

func dqDayOf(t *testing.T, svc *Service, q DayQuery) DayResult {
	t.Helper()
	res, err := svc.Day(q)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestDayListsEntriesInTimeOrder(t *testing.T) {
	q := dqSeed(t)
	res := dqDayOf(t, q.svc, DayQuery{Request: dqAll, Day: "2026-09-28", Detail: true})
	want := []string{EntryAllDayEvent, EntryMoment, EntryPrivate, EntryGroup, EntryMoment, EntryVideo,
		EntryPrivate, EntryEvent, EntryRecording}
	if got := dqKinds(res.Entries); !slices.Equal(got, want) || res.Total != 9 {
		t.Fatalf("entries = %v (total %d), want %v", got, res.Total, want)
	}
	e := res.Entries
	if e[0].Event == nil || e[0].Event.Title != "测试调休" || !e[0].Event.AllDay {
		t.Errorf("all-day event = %+v", e[0].Event)
	}
	place := "浙江省·杭州市·西湖区·断桥残雪"
	if want := (Entry{Kind: EntryMoment, StartAt: dqAt(t, "2026-09-27 22:30"), EndAt: dqAt(t, "2026-09-28 01:10"),
		FromPrevDay: true, Total: 2, Shots: 2, Place: place, People: []string{"妈妈"}, CoverID: "p-lake-3",
		PhotoIDs: []string{"p-lake-3", "p-lake-4"}}); !reflect.DeepEqual(e[1], want) {
		t.Errorf("moment from the day before =\n%+v\nwant\n%+v", e[1], want)
	}
	fm := true
	if want := (Entry{Kind: EntryPrivate, StartAt: dqAt(t, "2026-09-27 23:40"), EndAt: dqAt(t, "2026-09-28 00:20"),
		FromPrevDay: true, ChatID: "wxid_test_mom2", ChatName: "测试妈妈小号", Persons: []string{"妈妈"}, Total: 5,
		Mine: qsInt(2), FirstMine: &fm, Kinds: map[string]int{"call": 1}, FirstLocalID: 1, LastLocalID: 5}); !reflect.DeepEqual(e[2], want) {
		t.Errorf("private from the day before =\n%+v\nwant\n%+v", e[2], want)
	}
	if want := (Entry{Kind: EntryGroup, StartAt: dqAt(t, "2026-09-28 00:10"), EndAt: dqAt(t, "2026-09-28 00:10"),
		ChatID: "1001@chatroom", ChatName: "测试家族群", Total: 1, Mine: qsInt(0)}); !reflect.DeepEqual(e[3], want) {
		t.Errorf("group = %+v, want %+v", e[3], want)
	}
	if want := (Entry{Kind: EntryMoment, StartAt: dqAt(t, "2026-09-28 10:21"), EndAt: dqAt(t, "2026-09-28 10:21"),
		Total: 1, Shots: 1, Videos: 1, Place: place, CoverID: "v-lake-5", PhotoIDs: []string{"v-lake-5"}}); !reflect.DeepEqual(e[4], want) {
		t.Errorf("video moment = %+v, want %+v", e[4], want)
	}
	if want := (Entry{Kind: EntryVideo, StartAt: dqAt(t, "2026-09-28 10:21"), EndAt: dqAt(t, "2026-09-28 10:21"),
		MediaID: "v-lake-5", DurationMs: 35000, Chars: 120}); !reflect.DeepEqual(e[5], want) {
		t.Errorf("video transcript = %+v, want %+v", e[5], want)
	}
	// The hidden person's wxid is a chat like any other, but names no person.
	fm2 := false
	if want := (Entry{Kind: EntryPrivate, StartAt: dqAt(t, "2026-09-28 13:00"), EndAt: dqAt(t, "2026-09-28 13:20"),
		ChatID: "wxid_test_hidden", ChatName: "测试隐藏备注", Total: 5, Mine: qsInt(0), FirstMine: &fm2,
		Kinds: map[string]int{}, FirstLocalID: 1, LastLocalID: 5}); !reflect.DeepEqual(e[6], want) {
		t.Errorf("private with the hidden person's wxid = %+v, want %+v", e[6], want)
	}
	if ev := e[7]; ev.Event == nil || ev.Event.Title != "测试评审" || ev.Event.TimeZone != "Asia/Tokyo" ||
		ev.StartAt != dqAt(t, "2026-09-28 14:00") || ev.EndAt != dqAt(t, "2026-09-28 15:00") || ev.ToNextDay {
		t.Errorf("timed event = %+v", ev)
	}
	if want := (Entry{Kind: EntryRecording, StartAt: dqAt(t, "2026-09-28 21:30"), EndAt: dqAt(t, "2026-09-28 21:30"),
		MediaID: "r-1", DurationMs: 19000, Chars: 42, Transcribed: true}); !reflect.DeepEqual(e[8], want) {
		t.Errorf("recording = %+v, want %+v", e[8], want)
	}
	// 测试零星's segment and the hidden person's wxid's second one are under
	// 5 messages: both chats count, the second beside its listed segment.
	if res.SmallChats != 2 || res.SmallMessages != 4 {
		t.Errorf("small chats %d / %d, want 2 / 4", res.SmallChats, res.SmallMessages)
	}
	if !slices.Equal(res.Places, []string{"浙江省·杭州市·西湖区"}) || !slices.Equal(res.People, []string{"妈妈"}) {
		t.Errorf("places %v, people %v", res.Places, res.People)
	}
	if res.Trip == nil || *res.Trip != (TripRef{Start: "2026-09-27", End: "2026-09-28", Place: "浙江省·杭州市"}) || res.TripDayN != 2 {
		t.Errorf("trip %+v, day %d", res.Trip, res.TripDayN)
	}
	if res.Summary.PhotoShots != 2 || res.Summary.Wx.Total != 13 || res.Summary.Events != 2 || res.Summary.None {
		t.Errorf("summary = %+v", res.Summary)
	}
	for _, s := range res.Sources {
		if s.Status != "has" {
			t.Errorf("source %+v, want has", s)
		}
	}
}

func TestDayPrivateRowsAndSmallChats(t *testing.T) {
	q := dqSeed(t)
	res := dqDayOf(t, q.svc, DayQuery{Request: dqAll, Day: "2026-09-27"})
	if got := dqKinds(res.Entries); !slices.Equal(got, []string{EntryPrivate, EntryMoment, EntryMoment, EntryPrivate, EntryGroup}) {
		t.Fatalf("entries = %v", got)
	}
	fm := false
	// p-lake-1 was sent twice inside the segment; p-old belongs to no segment.
	if want := (Entry{Kind: EntryPrivate, StartAt: dqAt(t, "2026-09-27 08:12"), EndAt: dqAt(t, "2026-09-27 08:40"),
		ChatID: "wxid_test_mom", ChatName: "测试妈妈微信", Persons: []string{"妈妈"}, Total: 6, Mine: qsInt(2), FirstMine: &fm,
		Kinds: map[string]int{"image": 1, "voice": 1}, LibraryPhotos: []string{"p-lake-1"}, FirstLocalID: 1,
		LastLocalID: 6}); !reflect.DeepEqual(res.Entries[0], want) {
		t.Errorf("private with 妈妈 =\n%+v\nwant\n%+v", res.Entries[0], want)
	}
	if m := res.Entries[1]; m.CoverID != "p-lake-1" || !slices.Equal(m.People, []string{"测试老婆", "妈妈"}) || m.PhotoIDs != nil {
		t.Errorf("moment = %+v", m)
	}
	if m := res.Entries[2]; !m.ToNextDay || m.FromPrevDay || m.CoverID != "p-lake-3" {
		t.Errorf("moment into the next day = %+v", m)
	}
	if p := res.Entries[3]; p.ChatID != "wxid_test_mom2" || !p.ToNextDay || p.FromPrevDay {
		t.Errorf("private into the next day = %+v", p)
	}
	if g := res.Entries[4]; g.StartAt != dqAt(t, "2026-09-27 23:50") || g.Total != 1 || *g.Mine != 1 {
		t.Errorf("group = %+v", g)
	}
	if res.SmallChats != 0 {
		t.Errorf("small chats %d", res.SmallChats)
	}

	// 文件传输助手 is listed as a private segment of one's own; every segment
	// under 5 messages is counted, not listed: 测试妈妈微信's, and the self
	// chat's beside its listed one.
	res = dqDayOf(t, q.svc, DayQuery{Request: dqAll, Day: "2026-10-02"})
	if len(res.Entries) != 1 || res.SmallChats != 2 || res.SmallMessages != 2 {
		t.Fatalf("10-02 = %v, small %d/%d", dqKinds(res.Entries), res.SmallChats, res.SmallMessages)
	}
	if e := res.Entries[0]; !e.SelfChat || e.ChatName != "文件传输助手（发给自己）" || e.Persons != nil || e.Total != 5 ||
		*e.Mine != 5 || !*e.FirstMine {
		t.Errorf("self chat = %+v", e)
	}
}

func TestDayPages(t *testing.T) {
	q := dqSeed(t)
	res := dqDayOf(t, q.svc, DayQuery{Request: dqAll, Day: "2026-09-28", Start: 2, Limit: 3})
	if got := dqKinds(res.Entries); !slices.Equal(got, []string{EntryPrivate, EntryGroup, EntryMoment}) || res.Total != 9 {
		t.Errorf("page = %v (total %d)", got, res.Total)
	}
	res = dqDayOf(t, q.svc, DayQuery{Request: dqAll, Day: "2026-09-28", Start: 20})
	if len(res.Entries) != 0 || res.Total != 9 {
		t.Errorf("past the end: %v (total %d)", dqKinds(res.Entries), res.Total)
	}
	res = dqDayOf(t, q.svc, DayQuery{Request: dqAll, Day: "2026-09-28", Start: -1, Limit: 500})
	if len(res.Entries) != 9 {
		t.Errorf("a negative start and a large limit: %d entries", len(res.Entries))
	}
}

func TestDayEventsAcrossMidnight(t *testing.T) {
	q := dqSeed(t)
	res := dqDayOf(t, q.svc, DayQuery{Request: dqAll, Day: "2026-10-05"})
	if len(res.Entries) != 1 || res.Entries[0].Kind != EntryEvent || !res.Entries[0].ToNextDay ||
		res.Entries[0].Event.Title != "测试跨夜" {
		t.Errorf("10-05 = %+v", res.Entries)
	}
	// A timed event is listed on the day it starts only (contract §7.1).
	res = dqDayOf(t, q.svc, DayQuery{Request: dqAll, Day: "2026-10-06"})
	if len(res.Entries) != 0 || !res.Summary.None {
		t.Errorf("10-06 = %+v", res)
	}
	// Without calendar.read there is no event.
	res = dqDayOf(t, q.svc, DayQuery{Request: qsReq(true, true, true, false), Day: "2026-10-05"})
	if len(res.Entries) != 0 || res.Summary.Events != 0 || !res.Summary.None {
		t.Errorf("10-05 without calendar.read = %+v", res)
	}
}

func TestDaySources(t *testing.T) {
	q := dqSeed(t)
	for name, c := range map[string]struct {
		req  Request
		day  string
		want []DaySource
	}{
		"before every source": {dqAll, "2012-05-03", []DaySource{
			{Name: "照片", Status: "before", Since: "2026-09-20"}, {Name: "微信", Status: "before", Since: "2026-09-27"},
			{Name: "转写", Status: "before", Since: "2026-09-28"}, {Name: "录音", Status: "before", Since: "2026-09-28"},
			{Name: "日程", Status: "before", Since: "2026-09-28"}}},
		"after the last sync": {dqAll, "2026-10-09", []DaySource{
			{Name: "照片", Status: "after", Until: "2026-10-08"}, {Name: "微信", Status: "none"},
			{Name: "转写", Status: "none"}, {Name: "录音", Status: "none"}, {Name: "日程", Status: "after", Until: "2026-10-08"}}},
		"missing permissions": {dqMedia, "2026-09-28", []DaySource{
			{Name: "照片", Status: "has"}, {Name: "微信", Status: "missing", Perm: "wechat.read"},
			{Name: "转写", Status: "has"}, {Name: "录音", Status: "has"}, {Name: "日程", Status: "missing", Perm: "calendar.read"}}},
	} {
		res := dqDayOf(t, q.svc, DayQuery{Request: c.req, Day: c.day})
		if !reflect.DeepEqual(res.Sources, c.want) {
			t.Errorf("%s: sources =\n%+v\nwant\n%+v", name, res.Sources, c.want)
		}
	}
	if res := dqDayOf(t, q.svc, DayQuery{Request: dqAll, Day: "2012-05-03"}); !res.Summary.None || len(res.Entries) != 0 {
		t.Errorf("2012-05-03 = %+v", res)
	}

	q.source(SourceWechat, SourceError, dqAt(t, "2026-10-09 09:00"), "")
	if s := dqDayOf(t, q.svc, DayQuery{Request: dqAll, Day: "2026-09-28"}).Sources[1]; s.Status != "error" {
		t.Errorf("a failing WeChat read: %+v", s)
	}

	// While the build has not reached September, 微信 is "unbuilt" and lists nothing.
	q.source(SourceWechat, SourceOK, dqAt(t, "2026-10-09 09:00"), "")
	q.meta(MetaState, StateBuilding)
	q.meta(MetaWechatDoneFrom, "2026-10")
	res := dqDayOf(t, q.svc, DayQuery{Request: dqAll, Day: "2026-09-28"})
	if res.Sources[1].Status != "unbuilt" || res.SmallChats != 0 || !res.Summary.Wx.Unbuilt ||
		!slices.Equal(dqKinds(res.Entries), []string{EntryAllDayEvent, EntryMoment, EntryMoment, EntryVideo, EntryEvent, EntryRecording}) {
		t.Errorf("unbuilt month: %+v, entries %v", res.Sources[1], dqKinds(res.Entries))
	}

	// WeChat off on a node that never had it; a calendar never synced.
	empty := newQuerySeed(t)
	empty.source(SourceWechat, SourceOff, 0, "")
	res = dqDayOf(t, empty.svc, DayQuery{Request: dqAll, Day: "2026-09-28"})
	if want := []DaySource{{Name: "照片", Status: "none"}, {Name: "微信", Status: "off"}, {Name: "转写", Status: "none"},
		{Name: "录音", Status: "none"}, {Name: "日程", Status: "never"}}; !reflect.DeepEqual(res.Sources, want) {
		t.Errorf("an empty node: %+v", res.Sources)
	}
}

func TestDayPermissions(t *testing.T) {
	q := dqSeed(t)
	res := dqDayOf(t, q.svc, DayQuery{Request: dqMedia, Day: "2026-09-28"})
	if got := dqKinds(res.Entries); !slices.Equal(got, []string{EntryMoment, EntryMoment, EntryVideo, EntryRecording}) {
		t.Errorf("media-only entries = %v", got)
	}
	if res.SmallChats != 0 || res.Summary.Wx.Total != 0 || res.People != nil || res.Entries[0].People != nil {
		t.Errorf("media-only shows WeChat or people: %+v", res)
	}
	res = dqDayOf(t, q.svc, DayQuery{Request: dqWechat, Day: "2026-09-28"})
	if got := dqKinds(res.Entries); !slices.Equal(got, []string{EntryPrivate, EntryGroup, EntryPrivate}) {
		t.Errorf("wechat-only entries = %v", got)
	}
	if res.Places != nil || res.Trip != nil || res.Summary.PhotoShots != 0 || res.Entries[0].Persons != nil ||
		res.Entries[0].LibraryPhotos != nil {
		t.Errorf("wechat-only shows photos, places or people: %+v", res)
	}
	res = dqDayOf(t, q.svc, DayQuery{Request: qsReq(true, true, false, true), Day: "2026-09-27"})
	if res.People != nil || res.Entries[0].Persons != nil || res.Entries[1].People != nil {
		t.Errorf("without people.read: people %v, persons %v, moment people %v", res.People, res.Entries[0].Persons,
			res.Entries[1].People)
	}
	if _, err := q.svc.Day(DayQuery{Request: Request{Owner: "u2", Today: "2026-10-09", Media: true}, Day: "2026-09-28"}); !errors.Is(err, ErrOtherAccount) {
		t.Errorf("another account: %v", err)
	}
	if _, err := q.svc.Day(DayQuery{Request: dqAll, Day: "2026-9-28"}); err == nil {
		t.Error("a malformed day answered")
	}
}

// dqBuilt is a node whose index the real builders made (Tasks 3 and 4),
// read through a Service: a group chat and a private segment across
// midnight, two moments on 09-27 (one into 09-28), a message in October and
// two recordings on 09-28, one made on Tokyo time.
func dqBuilt(t *testing.T) (*tlFixture, *Service, Request) {
	t.Helper()
	fx := newTLFixture(t)
	const me = "wxid_test_me"
	fx.addPhoto("p-1", fx.local("2026-09-27 09:03"))
	fx.addPhoto("p-2", fx.local("2026-09-27 09:30"))
	fx.addPhoto("p-3", fx.local("2026-09-27 22:30"))
	fx.addPhoto("p-4", fx.local("2026-09-28 01:10"))
	msg := func(chat string, id int64, sender, at, kind string) wechat.Message {
		return wechat.Message{ChatID: chat, LocalID: id, Sender: sender, SentAt: fx.local(at), Kind: kind, Text: "x"}
	}
	fx.addMessages(
		msg("1001@chatroom", 1, me, "2026-09-27 23:50", "text"),
		msg("1001@chatroom", 2, "wxid_test_g1", "2026-09-28 00:10", "text"),
		msg("wxid_test_mom2", 1, me, "2026-09-27 23:40", "text"),
		msg("wxid_test_mom2", 2, "wxid_test_mom2", "2026-09-27 23:50", "text"),
		msg("wxid_test_mom2", 3, "wxid_test_mom2", "2026-09-28 00:00", "text"),
		msg("wxid_test_mom2", 4, me, "2026-09-28 00:10", "text"),
		msg("wxid_test_mom2", 5, "wxid_test_mom2", "2026-09-28 00:20", "call"),
		msg("wxid_test_mom", 1, "wxid_test_mom", "2026-10-02 09:00", "text"),
	)
	if err := fx.wc.SetSelf(me); err != nil {
		t.Fatal(err)
	}
	for _, r := range []*model.Recording{
		{ID: "r-1", Title: "测试录音", RelPath: "2026/r-1.m4a", Size: 1, DurationMs: 19000, RecordedAt: fx.local("2026-09-28 21:30"),
			TzOffsetMin: 540, Checksum: "rc-1", DeviceID: "d1", OwnerUserID: fixtureOwner},
		{ID: "r-2", Title: "测试录音二", RelPath: "2026/r-2.m4a", Size: 1, DurationMs: 60000, RecordedAt: fx.local("2026-09-28 08:00"),
			TzOffsetMin: 480, Checksum: "rc-2", DeviceID: "d1", OwnerUserID: fixtureOwner},
	} {
		if err := fx.db.CreateRecording(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := fx.db.SaveTranscript(&model.Transcript{Kind: model.TranscriptRecording, MediaID: "r-1",
		Status: model.TranscriptDone, Text: "测试录音文字", DurationMs: 19000}); err != nil {
		t.Fatal(err)
	}
	fx.refresh(true)
	if err := fx.b.BuildWechat(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	return fx, NewService(fx.cfg), Request{Owner: fixtureOwner, Today: "2026-10-09", Media: true, Wechat: true, People: true, Calendar: true}
}

// A group chat with messages at 23:50 and 00:10 is one row on each day with
// that day's count and times; a segment and a moment across midnight are on
// both days; a recording made on Tokyo time says so.
func TestDayAcrossMidnightFromTheBuilders(t *testing.T) {
	fx, svc, all := dqBuilt(t)
	day27 := dqDayOf(t, svc, DayQuery{Request: all, Day: "2026-09-27"})
	day28 := dqDayOf(t, svc, DayQuery{Request: all, Day: "2026-09-28"})
	if got := dqKinds(day27.Entries); !slices.Equal(got, []string{EntryMoment, EntryMoment, EntryPrivate, EntryGroup}) {
		t.Fatalf("09-27 entries = %v", got)
	}
	if got := dqKinds(day28.Entries); !slices.Equal(got, []string{EntryMoment, EntryPrivate, EntryGroup, EntryRecording, EntryRecording}) {
		t.Fatalf("09-28 entries = %v", got)
	}
	g27, g28 := day27.Entries[3], day28.Entries[2]
	if want := (Entry{Kind: EntryGroup, StartAt: fx.local("2026-09-27 23:50").Unix(), EndAt: fx.local("2026-09-27 23:50").Unix(),
		ChatID: "1001@chatroom", ChatName: "1001@chatroom", Total: 1, Mine: qsInt(1)}); !reflect.DeepEqual(g27, want) {
		t.Errorf("09-27 group = %+v, want %+v", g27, want)
	}
	if want := (Entry{Kind: EntryGroup, StartAt: fx.local("2026-09-28 00:10").Unix(), EndAt: fx.local("2026-09-28 00:10").Unix(),
		ChatID: "1001@chatroom", ChatName: "1001@chatroom", Total: 1, Mine: qsInt(0)}); !reflect.DeepEqual(g28, want) {
		t.Errorf("09-28 group = %+v, want %+v", g28, want)
	}
	fm := true
	private := Entry{Kind: EntryPrivate, StartAt: fx.local("2026-09-27 23:40").Unix(), EndAt: fx.local("2026-09-28 00:20").Unix(),
		ToNextDay: true, ChatID: "wxid_test_mom2", ChatName: "wxid_test_mom2", Total: 5, Mine: qsInt(2), FirstMine: &fm,
		Kinds: map[string]int{"call": 1}, FirstLocalID: 1, LastLocalID: 5}
	if !reflect.DeepEqual(day27.Entries[2], private) {
		t.Errorf("09-27 private =\n%+v\nwant\n%+v", day27.Entries[2], private)
	}
	private.ToNextDay, private.FromPrevDay = false, true
	if !reflect.DeepEqual(day28.Entries[1], private) {
		t.Errorf("09-28 private =\n%+v\nwant\n%+v", day28.Entries[1], private)
	}
	m27, m28 := day27.Entries[1], day28.Entries[0]
	if m27.CoverID != "p-3" || !m27.ToNextDay || m27.FromPrevDay || m28.CoverID != "p-3" || !m28.FromPrevDay || m28.ToNextDay ||
		m27.Shots != 2 || m27.StartAt != fx.local("2026-09-27 22:30").Unix() || m27.EndAt != fx.local("2026-09-28 01:10").Unix() {
		t.Errorf("moment across midnight: %+v / %+v", m27, m28)
	}
	if day27.Summary.PhotoShots != 3 || day27.Summary.Moments != 2 || day28.Summary.PhotoShots != 1 || day28.Summary.Moments != 1 {
		t.Errorf("photo counts: 09-27 %+v, 09-28 %+v", day27.Summary, day28.Summary)
	}
	if w := day27.Summary.Wx; w.Total != 3 || w.Private != 2 || w.Group != 1 || *w.Mine != 2 {
		t.Errorf("09-27 WeChat = %+v", w)
	}
	if w := day28.Summary.Wx; w.Total != 4 || w.Private != 3 || w.Group != 1 || *w.Mine != 1 {
		t.Errorf("09-28 WeChat = %+v", w)
	}
	r2, r1 := day28.Entries[3], day28.Entries[4]
	if r2.MediaID != "r-2" || r2.Transcribed || r2.Chars != 0 || r2.LocalOffsetMin != nil || r2.DurationMs != 60000 {
		t.Errorf("recording on home time = %+v", r2)
	}
	if r1.MediaID != "r-1" || !r1.Transcribed || r1.Chars != 6 || r1.LocalOffsetMin == nil || *r1.LocalOffsetMin != 540 {
		t.Errorf("recording on Tokyo time = %+v", r1)
	}
}

// A WeChat-only rebuild (the self wxid changed) hides the days of the months
// it has not reached from a request that reads WeChat, gives them back month
// by month, and get_day says 微信 is not built yet while photos are listed.
func TestDaysAndDayDuringAWechatOnlyRebuild(t *testing.T) {
	fx, svc, all := dqBuilt(t)
	if err := fx.b.ResetWechat(ReasonSelf); err != nil {
		t.Fatal(err)
	}
	q := DaysQuery{Request: all, From: "2026-09-26", To: "2026-10-05"}
	res, err := svc.Days(q)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 0 || res.UnbuiltBefore != "2026-10" || res.Status.State != StateBuilding || res.Status.Reason != ReasonSelf {
		t.Fatalf("before the first month: %v, unbuilt %q, status %+v", dqDays(res.Rows), res.UnbuiltBefore, res.Status)
	}
	media := Request{Owner: fixtureOwner, Today: "2026-10-09", Media: true}
	if res, err := svc.Days(DaysQuery{Request: media, From: q.From, To: q.To}); err != nil || len(res.Rows) != 10 || res.UnbuiltBefore != "" {
		t.Errorf("media-only during the rebuild: %v, unbuilt %q, %v", dqDays(res.Rows), res.UnbuiltBefore, err)
	}
	day := dqDayOf(t, svc, DayQuery{Request: all, Day: "2026-09-27"})
	if day.Sources[1] != (DaySource{Name: "微信", Status: "unbuilt"}) || day.Sources[0].Status != "has" ||
		!slices.Equal(dqKinds(day.Entries), []string{EntryMoment, EntryMoment}) {
		t.Errorf("get_day during the rebuild: %+v, entries %v", day.Sources, dqKinds(day.Entries))
	}

	var during DaysResult
	var duringErr error
	if err := fx.b.BuildWechat(context.Background(), func(month string) {
		if month == "2026-10" {
			during, duringErr = svc.Days(q)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if duringErr != nil {
		t.Fatal(duringErr)
	}
	want := []string{"2026-10-05", "2026-10-04", "2026-10-03", "2026-10-02", "2026-10-01"}
	if got := dqDays(during.Rows); !slices.Equal(got, want) || during.UnbuiltBefore != "2026-09" || during.Rows[3].Wx.Total != 1 {
		t.Fatalf("after 2026-10: %v, unbuilt %q", got, during.UnbuiltBefore)
	}

	res, err = svc.Days(q)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 10 || res.UnbuiltBefore != "" || res.Status.State != StateReady ||
		res.Rows[8].Day != "2026-09-27" || res.Rows[8].Wx.Total != 3 || res.Rows[7].Wx.Total != 4 {
		t.Errorf("after the rebuild: %v, unbuilt %q, state %q", dqDays(res.Rows), res.UnbuiltBefore, res.Status.State)
	}
}

// A segment under 5 messages counts in get_day's 零星 line on each day it
// touches, with that day's messages only, also beside a listed segment of
// the same chat; list_days chat= counts the same segments (Small). On
// 09-30 a small segment comes in from the day before while a listed one
// goes on into the next day, so the WeChat store says which of that day's
// messages are the small one's.
func TestDaySmallSegmentsAcrossMidnight(t *testing.T) {
	fx := newTLFixture(t)
	const chat = "wxid_test_mom"
	var msgs []wechat.Message
	for i, at := range []string{
		// small, 09-27 → 09-28; small, inside 09-28
		"2026-09-27 23:50", "2026-09-28 00:10", "2026-09-28 10:00",
		// listed, inside 09-28
		"2026-09-28 12:00", "2026-09-28 12:05", "2026-09-28 12:10", "2026-09-28 12:15", "2026-09-28 12:20",
		// small, 09-29 → 09-30
		"2026-09-29 23:50", "2026-09-30 00:10",
		// listed, 09-30 → 10-01
		"2026-09-30 23:30", "2026-09-30 23:40", "2026-09-30 23:50", "2026-10-01 00:00", "2026-10-01 00:10", "2026-10-01 00:20",
	} {
		msgs = append(msgs, wechat.Message{ChatID: chat, LocalID: int64(i + 1), Sender: chat, SentAt: fx.local(at),
			Kind: "text", Text: "x"})
	}
	fx.addMessages(msgs...)
	if err := fx.wc.SetSelf("wxid_test_me"); err != nil {
		t.Fatal(err)
	}
	fx.refresh(true)
	if err := fx.b.BuildWechat(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	req := Request{Owner: fixtureOwner, Today: "2026-10-09", Wechat: true}
	want := map[string][5]int{ // listed segments, small chats, small messages; list_days' Big, Small
		"2026-09-27": {0, 1, 1, 0, 1},
		"2026-09-28": {1, 1, 2, 1, 2},
		"2026-09-29": {0, 1, 1, 0, 1},
		"2026-09-30": {1, 1, 1, 1, 1},
		"2026-10-01": {1, 0, 0, 1, 0},
	}
	svc := NewService(fx.cfg)
	days, err := svc.Days(DaysQuery{Request: req, ChatID: chat, Asc: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := dqDays(days.Rows); !slices.Equal(got, []string{"2026-09-27", "2026-09-28", "2026-09-29", "2026-09-30", "2026-10-01"}) {
		t.Fatalf("list_days chat= days = %v", got)
	}
	for _, r := range days.Rows {
		w := want[r.Day]
		res := dqDayOf(t, svc, DayQuery{Request: req, Day: r.Day})
		if got := [5]int{len(res.Entries), res.SmallChats, res.SmallMessages, r.Chat.Big, r.Chat.Small}; got != w {
			t.Errorf("%s: listed, small chats, small messages, Big, Small = %v, want %v", r.Day, got, w)
		}
	}
}
