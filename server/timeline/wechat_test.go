package timeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/wechat"
)

const (
	wxtMom   = "wxid_test_mom"
	wxtMe    = "wxid_test_me"
	wxtAunt  = "wxid_test_aunt"
	wxtGroup = "1001@chatroom"
)

// wxtBuild runs BuildWechat to the end.
func wxtBuild(t *testing.T, fx *tlFixture) {
	t.Helper()
	if err := fx.b.BuildWechat(context.Background(), nil); err != nil {
		t.Fatalf("BuildWechat: %v", err)
	}
}

// wxtState is the WeChat side of fx's index as text: segments, chat_days,
// the days' WeChat columns and chat_marks (updated_at left out).
func wxtState(fx *tlFixture) string {
	return strings.Join([]string{
		fx.dump(`SELECT chat_id, start_local_id, end_local_id, day, end_day, start_at, end_at, kind, total, mine,
			first_mine, kinds FROM segments ORDER BY chat_id, start_at`),
		fx.dump(`SELECT chat_id, day, kind, total, mine, first_at, last_at, segments, big_segments FROM chat_days
			ORDER BY chat_id, day`),
		fx.dump(`SELECT day, photo_items, wx_total, wx_mine, wx_private, wx_private_mine, wx_group, wx_group_mine,
			wx_private_chats, wx_group_chats FROM days ORDER BY day`),
		fx.dump(`SELECT chat_id, messages, last_local_id, last_at FROM chat_marks ORDER BY chat_id`),
	}, "\n--\n")
}

// wxtHook records the Changes s reports; the returned func hands them over
// and forgets them.
func wxtHook(s *wechat.Store) func() []wechat.Change {
	var got []wechat.Change
	s.SetOnChanged(func(c []wechat.Change) { got = append(got, c...) })
	return func() []wechat.Change {
		out := got
		got = nil
		return out
	}
}

// wxtApply applies changes and fails the test on an error.
func wxtApply(t *testing.T, fx *tlFixture, changes []wechat.Change) {
	t.Helper()
	if len(changes) == 0 {
		t.Fatal("the store reported no change")
	}
	if err := fx.b.ApplyWechatChanges(context.Background(), changes); err != nil {
		t.Fatalf("ApplyWechatChanges: %v", err)
	}
}

// wxtSetSelf records the account wxtMe as the store's own.
func wxtSetSelf(t *testing.T, s *wechat.Store) {
	t.Helper()
	if err := s.SetSelf(wxtMe); err != nil {
		t.Fatal(err)
	}
	if _, self, err := s.Self(); err != nil || self != wxtMe {
		t.Fatalf("Self = %q, %v", self, err)
	}
}

func TestBuildWechatJoinsASegmentAcrossAMonthBoundary(t *testing.T) {
	fx := newTLFixture(t)
	times := []string{"2026-09-30 23:40", "2026-09-30 23:50", "2026-10-01 00:10", "2026-10-01 00:20", "2026-10-01 00:30"}
	for i, at := range times {
		kind := "text"
		if i == 3 {
			kind = "image"
		}
		fx.addMessage(wxtMom, int64(i+1), wxtMom, fx.local(at), kind)
	}
	at := func(i int) int64 { return fx.local(times[i]).Unix() }
	var months []string
	if err := fx.b.BuildWechat(context.Background(), func(m string) { months = append(months, m) }); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(months) != "[2026-10 2026-09]" {
		t.Errorf("progress = %v, want the newest month first", months)
	}
	// October was cut first (3 messages, not big); September's last segment
	// ends 20 minutes before it starts, so the two became one big segment.
	want := fmt.Sprintf(`wxid_test_mom|1|5|2026-09-30|2026-10-01|%d|%d|private|5|<nil>|<nil>|{"image":1}`, at(0), at(4))
	if got := fx.dump(`SELECT chat_id, start_local_id, end_local_id, day, end_day, start_at, end_at, kind, total, mine,
		first_mine, kinds FROM segments`); got != want {
		t.Errorf("segments:\n%s\nwant:\n%s", got, want)
	}
	want = fmt.Sprintf("wxid_test_mom|2026-09-30|private|2|<nil>|%d|%d|1|1\nwxid_test_mom|2026-10-01|private|3|<nil>|%d|%d|1|1",
		at(0), at(1), at(2), at(4))
	if got := fx.dump(`SELECT chat_id, day, kind, total, mine, first_at, last_at, segments, big_segments FROM chat_days
		ORDER BY day`); got != want {
		t.Errorf("chat_days (October's big_segments recounted after the merge):\n%s\nwant:\n%s", got, want)
	}
	if fx.meta(MetaState) != StateReady || fx.meta(MetaWechatDoneFrom) != "2026-09" || fx.meta(MetaBuiltAt) == "" ||
		fx.meta(MetaRebuildReason) != "" {
		t.Errorf("meta after the build:\n%s", fx.dump(`SELECT key, value FROM meta ORDER BY key`))
	}
}

func TestBuildWechatResumesWhereItStopped(t *testing.T) {
	fx := newTLFixture(t)
	fx.addMessage(wxtMom, 1, wxtMom, fx.local("2026-09-30 23:50"), "text")
	fx.addMessage(wxtMom, 2, wxtMom, fx.local("2026-10-01 00:10"), "text")
	fx.addMessage(wxtMom, 3, wxtMom, fx.local("2026-10-02 09:00"), "voice")
	fx.addMessage(wxtGroup, 1, wxtAunt, fx.local("2026-09-12 20:00"), "text")
	fx.addMessage(wxtGroup, 2, wxtAunt, fx.local("2026-08-20 20:00"), "image")

	ctx, cancel := context.WithCancel(context.Background())
	var months []string
	err := fx.b.BuildWechat(ctx, func(m string) { months = append(months, m); cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("BuildWechat stopped after its first month = %v, want context.Canceled", err)
	}
	if fmt.Sprint(months) != "[2026-10]" || fx.meta(MetaWechatDoneFrom) != "2026-10" || fx.meta(MetaState) != StateBuilding {
		t.Fatalf("after the stop: months %v, wechat_done_from %q, state %q", months, fx.meta(MetaWechatDoneFrom), fx.meta(MetaState))
	}

	// A restart: a new Builder over the same index goes on with September.
	months = nil
	if err := NewBuilder(fx.cfg).BuildWechat(context.Background(), func(m string) { months = append(months, m) }); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(months) != "[2026-09 2026-08]" || fx.meta(MetaState) != StateReady {
		t.Fatalf("resumed: months %v, state %q", months, fx.meta(MetaState))
	}
	resumed := wxtState(fx)

	if err := fx.b.ResetWechat(ReasonBackfill); err != nil {
		t.Fatal(err)
	}
	wxtBuild(t, fx)
	if whole := wxtState(fx); whole != resumed {
		t.Errorf("a resumed build differs from a build in one go:\n%s\nwant:\n%s", resumed, whole)
	}
	if n := fx.count(`SELECT count(*) FROM segments WHERE chat_id = ? AND day = '2026-09-30' AND end_day = '2026-10-01'`, wxtMom); n != 1 {
		t.Errorf("the segment across the month boundary: %d rows, want 1", n)
	}
}

func TestBuildWechatResumesWithTheSelfItStartedWith(t *testing.T) {
	fx := newTLFixture(t)
	fx.addMessage(wxtMom, 1, wxtMe, fx.local("2026-09-12 10:00"), "text")
	fx.addMessage(wxtMom, 2, wxtMe, fx.local("2026-10-02 10:00"), "text")
	ctx, cancel := context.WithCancel(context.Background())
	if err := fx.b.BuildWechat(ctx, func(string) { cancel() }); !errors.Is(err, context.Canceled) {
		t.Fatalf("BuildWechat = %v, want it stopped after October", err)
	}
	// The self wxid becomes known before the build resumes.
	wxtSetSelf(t, fx.wc)
	b := NewBuilder(fx.cfg)
	if err := b.BuildWechat(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got := fx.dump(`SELECT day, coalesce(mine, 'NULL') FROM segments ORDER BY day`); got != "2026-09-12|NULL\n2026-10-02|NULL" {
		t.Errorf("segments = %q; want both months cut without a self wxid, as the build started", got)
	}
	if due, err := b.WechatDue(); err != nil || due != ReasonSelf {
		t.Errorf("WechatDue = %q, %v; want %q", due, err, ReasonSelf)
	}
}

func TestBuildWechatSumsEachDayAndLeavesSystemChatsOut(t *testing.T) {
	fx := newTLFixture(t)
	fx.addMessage(wxtMom, 1, wxtMom, fx.local("2026-09-15 10:00"), "text")
	fx.addMessage(wxtMom, 2, wxtMe, fx.local("2026-09-15 10:05"), "text")
	fx.addMessage(wechat.FileHelper, 1, wxtMe, fx.local("2026-09-15 11:00"), "app")
	fx.addMessage(wxtGroup, 1, wxtAunt, fx.local("2026-09-15 12:00"), "text")
	fx.addMessage(wxtGroup, 2, wxtMe, fx.local("2026-09-15 12:01"), "text")
	fx.addMessage(wxtGroup, 3, wxtAunt, fx.local("2026-09-15 12:02"), "text")
	fx.addMessage("weixin", 1, "weixin", fx.local("2026-09-15 13:00"), "text")
	fx.addMessage("gh_test_news", 1, "gh_test_news", fx.local("2026-09-15 14:00"), "app")
	wxtSetSelf(t, fx.wc)
	wxtBuild(t, fx)

	// wx_total|wx_mine|wx_private|wx_private_mine|wx_group|wx_group_mine|wx_private_chats|wx_group_chats
	if got := fx.dump(`SELECT wx_total, wx_mine, wx_private, wx_private_mine, wx_group, wx_group_mine, wx_private_chats,
		wx_group_chats FROM days WHERE day = '2026-09-15'`); got != "6|3|3|2|3|1|2|1" {
		t.Errorf("days.wx_* = %s, want 6|3|3|2|3|1|2|1 (文件传输助手 counted as private; weixin and gh_ left out)", got)
	}
	if got := fx.dump(`SELECT chat_id, kind, total, mine FROM chat_days ORDER BY chat_id`); got !=
		"1001@chatroom|group|3|1\nfilehelper|self|1|1\nwxid_test_mom|private|2|1" {
		t.Errorf("chat_days:\n%s", got)
	}
	if got := fx.dump(`SELECT chat_id, total, mine, first_mine FROM segments ORDER BY chat_id`); got !=
		"1001@chatroom|3|1|0\nfilehelper|1|1|1\nwxid_test_mom|2|1|0" {
		t.Errorf("segments:\n%s", got)
	}
	if got := fx.dump(`SELECT chat_id, messages, last_local_id FROM chat_marks ORDER BY chat_id`); got !=
		"1001@chatroom|3|3\nfilehelper|1|1\nwxid_test_mom|2|2" {
		t.Errorf("chat_marks (counted chats only):\n%s", got)
	}
	backfill, err := fx.wc.BackfillState()
	if err != nil {
		t.Fatal(err)
	}
	if fx.meta(MetaSelf) != wxtMe || fx.meta(MetaWechatReparse) != backfill {
		t.Errorf("meta self_wxid %q, wechat_reparse %q; want %q, %q", fx.meta(MetaSelf), fx.meta(MetaWechatReparse), wxtMe, backfill)
	}
}

func TestBuildWechatLeavesMineUnknownWithoutTheSelfWxid(t *testing.T) {
	fx := newTLFixture(t)
	fx.addMessage(wxtMom, 1, wxtMom, fx.local("2026-09-15 10:00"), "text")
	fx.addMessage(wxtMom, 2, wxtMe, fx.local("2026-09-15 10:05"), "text")
	fx.addMessage(wxtGroup, 1, wxtMe, fx.local("2026-09-15 12:00"), "text")
	wxtBuild(t, fx)
	if got := fx.dump(`SELECT mine, first_mine FROM segments`); got != "<nil>|<nil>\n<nil>|<nil>" {
		t.Errorf("segments mine, first_mine = %q; want NULL", got)
	}
	if got := fx.dump(`SELECT mine FROM chat_days`); got != "<nil>\n<nil>" {
		t.Errorf("chat_days mine = %q; want NULL", got)
	}
	if got := fx.dump(`SELECT wx_total, wx_mine, wx_private_mine, wx_group_mine FROM days`); got != "3|<nil>|<nil>|<nil>" {
		t.Errorf("days = %q; want 3 messages and the mine columns NULL", got)
	}
}

func TestBuildWechatCountsALibraryImageAsThePhoto(t *testing.T) {
	fx := newTLFixture(t)
	fx.addPhoto("lib1", fx.local("2026-09-15 08:00"), photoChecksum("sha-lib1"))
	fx.addPhoto("lib2", fx.local("2026-09-14 08:00"), photoChecksum("sha-lib2"))
	fx.addMessage(wxtMom, 1, wxtMom, fx.local("2026-09-15 10:00"), "image") // the library photo lib1
	fx.addMessage(wxtMom, 2, wxtMom, fx.local("2026-09-15 10:01"), "image") // another file
	fx.addMessage(wxtMom, 3, wxtMom, fx.local("2026-09-15 10:02"), "image") // a file of no message link
	fx.addMediaLink(wxtMom, 1, "sha-lib1")
	fx.addMediaLink(wxtMom, 2, "sha-other")
	fx.addChatMedia(wxtMom, "sha-lib2", "2026-09") // lib2, known only at chat level
	fx.refresh(false)
	if got := fx.dump(`SELECT photo_id, chat_id, local_id FROM photo_wechat`) + " / " +
		fx.dump(`SELECT photo_id, chat_id FROM photo_chat_media`); got != "lib1|wxid_test_mom|1 / lib2|wxid_test_mom" {
		t.Fatalf("photos also in WeChat = %s", got)
	}
	wxtBuild(t, fx)
	if got := fx.dump(`SELECT total, kinds FROM segments`); got != `3|{"image":2}` {
		t.Errorf("segment = %s; want 3 messages, 2 images (the library photo counts as the photo)", got)
	}
}

func TestBuildWechatWaitsOnlyForAStartingStore(t *testing.T) {
	fx := newTLFixture(t)
	synced := fx.local("2026-10-09 09:00")
	fx.wx.LastRunAt = synced
	fx.addMessage(wxtMom, 1, wxtMom, fx.local("2026-09-15 10:00"), "text")
	wxtBuild(t, fx)
	built := sourceRow{Source: SourceWechat, State: SourceOK, FirstDay: "2026-09-15", LastDay: "2026-09-15", SyncedAt: synced.Unix()}
	if r, _ := fx.source(SourceWechat); r != built {
		t.Fatalf("wechat row after the build = %+v, want %+v", r, built)
	}
	gen := fx.idx.Gen()
	if err := fx.b.BuildWechat(context.Background(), nil); err != nil || fx.idx.Gen() != gen {
		t.Errorf("BuildWechat on a ready index = %v, Gen %d → %d; want nil and no write", err, gen, fx.idx.Gen())
	}

	if err := fx.b.ResetWechat(ReasonSelf); err != nil {
		t.Fatal(err)
	}
	fx.wx = WechatState{On: true, Starting: true}
	gen = fx.idx.Gen()
	if err := fx.b.BuildWechat(context.Background(), nil); !errors.Is(err, ErrWechatNotReady) || fx.idx.Gen() != gen {
		t.Fatalf("WeChat still starting: %v, Gen %d → %d; want ErrWechatNotReady and no write", err, gen, fx.idx.Gen())
	}
	if fx.meta(MetaState) != StateBuilding {
		t.Fatalf("state = %q, want building", fx.meta(MetaState))
	}

	// The start failed (no account, a Windows node): WeChat reads as off.
	fx.wx = WechatState{On: true}
	if err := fx.b.BuildWechat(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if fx.meta(MetaState) != StateReady || fx.meta(MetaRebuildReason) != "" || fx.meta(MetaBuiltAt) == "" {
		t.Errorf("meta after a failed start:\n%s", fx.dump(`SELECT key, value FROM meta ORDER BY key`))
	}
	if n := fx.count(`SELECT count(*) FROM chat_marks`); n != 0 {
		t.Errorf("chat_marks = %d rows, want none", n)
	}
	off := built
	off.State = SourceOff
	if r, _ := fx.source(SourceWechat); r != off {
		t.Errorf("wechat row = %+v, want %+v (off, its days and synced_at kept)", r, off)
	}
}

func TestBuildWechatFinishedWithoutAStoreIsCompletedByTheReconcile(t *testing.T) {
	fx := newTLFixture(t)
	fx.addMessage(wxtMom, 1, wxtMom, fx.local("2026-10-02 09:00"), "text")
	fx.addMessage(wxtGroup, 1, wxtAunt, fx.local("2026-09-12 20:00"), "text")
	ctx, cancel := context.WithCancel(context.Background())
	if err := fx.b.BuildWechat(ctx, func(string) { cancel() }); !errors.Is(err, context.Canceled) {
		t.Fatalf("BuildWechat = %v, want it stopped after October", err)
	}
	if n := fx.count(`SELECT count(*) FROM chat_marks`); n != 2 {
		t.Fatalf("chat_marks of the fresh build = %d, want 2 (written before its first month)", n)
	}

	// The next process cannot start WeChat: the build finishes without it.
	fx.wx = WechatState{On: true}
	if err := NewBuilder(fx.cfg).BuildWechat(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if fx.meta(MetaState) != StateReady || fx.count(`SELECT count(*) FROM chat_marks`) != 0 {
		t.Fatalf("state %q, %d chat_marks; want ready and none", fx.meta(MetaState), fx.count(`SELECT count(*) FROM chat_marks`))
	}

	// A later process has the store: its startup reconcile builds what is missing.
	fx.wx = WechatState{On: true, Store: fx.wc}
	b := NewBuilder(fx.cfg)
	if due, err := b.WechatDue(); err != nil || due != "" {
		t.Fatalf("WechatDue = %q, %v; want nothing due", due, err)
	}
	n, err := b.ReconcileWechat(context.Background())
	if err != nil || n != 2 {
		t.Fatalf("ReconcileWechat = %d, %v; want both chats", n, err)
	}
	reconciled := wxtState(fx)
	if err := b.ResetWechat(ReasonSelf); err != nil {
		t.Fatal(err)
	}
	if err := b.BuildWechat(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if whole := wxtState(fx); whole != reconciled {
		t.Errorf("after the reconcile:\n%s\nwant (a whole build):\n%s", reconciled, whole)
	}
}

func TestApplyWechatChangesJoinsAndBridgesSegments(t *testing.T) {
	fx := newTLFixture(t)
	fx.addMessage(wxtMom, 1, wxtMom, fx.local("2026-09-15 10:00"), "text")
	fx.addMessage(wxtMom, 2, wxtMom, fx.local("2026-09-15 10:10"), "text")
	fx.addMessage(wxtMom, 3, wxtMom, fx.local("2026-09-15 11:00"), "text")
	fx.addMessage(wxtMom, 4, wxtMom, fx.local("2026-09-15 11:05"), "text")
	wxtBuild(t, fx)
	hook := wxtHook(fx.wc)

	// 25 minutes after the second segment: it joins it.
	fx.addMessage(wxtMom, 5, wxtMom, fx.local("2026-09-15 11:30"), "text")
	wxtApply(t, fx, hook())
	if got := fx.dump(`SELECT start_local_id, end_local_id, total FROM segments ORDER BY start_at`); got != "1|2|2\n3|5|3" {
		t.Errorf("after a joining message: %q, want 1|2|2 and 3|5|3", got)
	}
	// 25 minutes from both segments: they become one big segment.
	fx.addMessage(wxtMom, 6, wxtMom, fx.local("2026-09-15 10:35"), "text")
	wxtApply(t, fx, hook())
	if got := fx.dump(`SELECT start_local_id, end_local_id, total FROM segments`); got != "1|5|6" {
		t.Errorf("after a bridging message: %q, want 1|5|6", got)
	}
	if got := fx.dump(`SELECT total, segments, big_segments FROM chat_days`); got != "6|1|1" {
		t.Errorf("chat_days = %q, want 6|1|1", got)
	}
	if got := fx.dump(`SELECT wx_total, wx_private, wx_private_chats FROM days`); got != "6|6|1" {
		t.Errorf("days = %q, want 6|6|1", got)
	}
	if got, want := fx.dump(`SELECT messages, last_local_id, last_at FROM chat_marks`),
		fmt.Sprintf("6|6|%d", fx.local("2026-09-15 11:30").Unix()); got != want {
		t.Errorf("chat_marks = %q, want %q", got, want)
	}
}

func TestApplyWechatChangesWidensOverASegmentAcrossMidnight(t *testing.T) {
	fx := newTLFixture(t)
	fx.addMessage(wxtMom, 1, wxtMom, fx.local("2026-09-15 23:50"), "text")
	fx.addMessage(wxtMom, 2, wxtMom, fx.local("2026-09-16 00:20"), "text")
	wxtBuild(t, fx)
	hook := wxtHook(fx.wc)
	// An older batch synced late: its last message is 20 minutes before the
	// stored segment, which runs into the next day.
	fx.addMessages(
		wechat.Message{ChatID: wxtMom, LocalID: 10, Sender: wxtMom, SentAt: fx.local("2026-09-15 22:40"), Kind: "text", Text: "x"},
		wechat.Message{ChatID: wxtMom, LocalID: 11, Sender: wxtMom, SentAt: fx.local("2026-09-15 23:00"), Kind: "text", Text: "x"},
		wechat.Message{ChatID: wxtMom, LocalID: 12, Sender: wxtMom, SentAt: fx.local("2026-09-15 23:30"), Kind: "text", Text: "x"},
	)
	changes := hook()
	if fmt.Sprint(changes) != fmt.Sprint([]wechat.Change{{ChatID: wxtMom, MinAt: fx.local("2026-09-15 22:40").Unix(),
		MaxAt: fx.local("2026-09-15 23:30").Unix()}}) {
		t.Fatalf("changes = %v", changes)
	}
	wxtApply(t, fx, changes)
	want := fmt.Sprintf("10|2|2026-09-15|2026-09-16|%d|%d|5", fx.local("2026-09-15 22:40").Unix(), fx.local("2026-09-16 00:20").Unix())
	if got := fx.dump(`SELECT start_local_id, end_local_id, day, end_day, start_at, end_at, total FROM segments`); got != want {
		t.Errorf("segments = %q, want %q", got, want)
	}
	if got := fx.dump(`SELECT day, total, segments, big_segments FROM chat_days ORDER BY day`); got !=
		"2026-09-15|4|1|1\n2026-09-16|1|1|1" {
		t.Errorf("chat_days = %q; want the next day's row recounted too", got)
	}

	// A message at noon that day: the evening segment runs past midnight, so
	// the window takes in the next day and the segment stays whole.
	fx.addMessage(wxtMom, 13, wxtMom, fx.local("2026-09-15 12:00"), "text")
	wxtApply(t, fx, hook())
	want = "13|13|2026-09-15|2026-09-15|1\n10|2|2026-09-15|2026-09-16|5"
	if got := fx.dump(`SELECT start_local_id, end_local_id, day, end_day, total FROM segments ORDER BY start_at`); got != want {
		t.Errorf("after a noon message: segments = %q, want %q", got, want)
	}
	if got := fx.dump(`SELECT day, total, segments, big_segments FROM chat_days ORDER BY day`); got !=
		"2026-09-15|5|2|1\n2026-09-16|1|1|1" {
		t.Errorf("after a noon message: chat_days = %q", got)
	}
}

func TestApplyWechatChangesFollowsASenderRewrite(t *testing.T) {
	fx := newTLFixture(t)
	fx.addMessage(wxtMom, 1, wxtMom, fx.local("2026-09-15 10:00"), "text")
	fx.addMessage(wxtMom, 2, wxtMe, fx.local("2026-09-15 10:01"), "text")
	fx.addMessage(wxtMom, 3, wxtMom, fx.local("2026-09-15 10:02"), "text")
	wxtSetSelf(t, fx.wc)
	wxtBuild(t, fx)
	if got := fx.dump(`SELECT mine, first_mine FROM segments`); got != "1|0" {
		t.Fatalf("before: mine, first_mine = %q", got)
	}
	hook := wxtHook(fx.wc)
	// A history re-read finds that message 1 was the account's own.
	fx.addMessages(wechat.Message{ChatID: wxtMom, LocalID: 1, Sender: wxtMe, SentAt: fx.local("2026-09-15 10:00"), Kind: "text", Text: "x"})
	wxtApply(t, fx, hook())
	if got := fx.dump(`SELECT mine, first_mine FROM segments`); got != "2|1" {
		t.Errorf("segment mine, first_mine = %q, want 2|1", got)
	}
	if got := fx.dump(`SELECT c.mine, d.wx_mine, d.wx_private_mine FROM chat_days c JOIN days d ON d.day = c.day`); got != "2|2|2" {
		t.Errorf("chat_days and days mine = %q, want 2|2|2", got)
	}
}

func TestApplyWechatChangesWritesTheWechatRow(t *testing.T) {
	fx := newTLFixture(t)
	fx.wx.LastRunAt = fx.local("2026-10-09 08:00")
	fx.addMessage(wxtMom, 1, wxtMom, fx.local("2026-09-15 10:00"), "text")
	wxtBuild(t, fx)
	hook := wxtHook(fx.wc)
	fx.wx.LastRunAt = fx.local("2026-10-09 09:00")
	fx.addMessage(wxtMom, 2, wxtMom, fx.local("2026-10-08 20:00"), "text")
	wxtApply(t, fx, hook())
	want := sourceRow{Source: SourceWechat, State: SourceOK, FirstDay: "2026-09-15", LastDay: "2026-10-08",
		SyncedAt: fx.local("2026-10-09 09:00").Unix()}
	if r, _ := fx.source(SourceWechat); r != want {
		t.Errorf("wechat row = %+v, want %+v", r, want)
	}
}

func TestApplyWechatChangesKeepsTheMarkWhileTheChatHasUncutRows(t *testing.T) {
	fx := newTLFixture(t)
	fx.addMessage(wxtMom, 1, wxtMom, fx.local("2026-09-10 10:00"), "text")
	wxtBuild(t, fx)
	built := fx.dump(`SELECT chat_id, messages, last_local_id, last_at FROM chat_marks`)
	// Stored while no hook was set (the syncer's first pass after a
	// restart), on a day the next change's window leaves out.
	fx.addMessage(wxtMom, 2, wxtMom, fx.local("2026-09-14 23:50"), "text")
	hook := wxtHook(fx.wc)
	fx.addMessage(wxtMom, 3, wxtMom, fx.local("2026-09-15 09:00"), "text")
	wxtApply(t, fx, hook())
	if got := fx.dump(`SELECT start_local_id FROM segments ORDER BY start_at`); got != "1\n3" {
		t.Fatalf("segments after the apply start at local ids %q, want 1 and 3 (the window is 2026-09-15)", got)
	}
	if got := fx.dump(`SELECT chat_id, messages, last_local_id, last_at FROM chat_marks`); got != built {
		t.Errorf("chat_marks = %q, want the build's %q: the segments hold 2 of the chat's 3 messages", got, built)
	}

	// The startup reconcile still sees the chat and cuts it whole.
	n, err := fx.b.ReconcileWechat(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("ReconcileWechat = %d, %v; want the chat recomputed", n, err)
	}
	if got := fx.dump(`SELECT start_local_id FROM segments ORDER BY start_at`); got != "1\n2\n3" {
		t.Errorf("segments after the reconcile start at local ids %q, want 1, 2 and 3", got)
	}
	reconciled := wxtState(fx)
	if err := fx.b.ResetWechat(ReasonSelf); err != nil {
		t.Fatal(err)
	}
	wxtBuild(t, fx)
	if whole := wxtState(fx); whole != reconciled {
		t.Errorf("after the reconcile:\n%s\nwant (a whole build):\n%s", reconciled, whole)
	}

	// With every row cut, an apply moves the mark again.
	fx.addMessage(wxtMom, 4, wxtMom, fx.local("2026-09-15 09:10"), "text")
	wxtApply(t, fx, hook())
	if got, want := fx.dump(`SELECT chat_id, messages, last_local_id, last_at FROM chat_marks`),
		fmt.Sprintf("%s|4|4|%d", wxtMom, fx.local("2026-09-15 09:10").Unix()); got != want {
		t.Errorf("chat_marks after a whole chat's apply = %q, want %q", got, want)
	}
	if n, err := fx.b.ReconcileWechat(context.Background()); err != nil || n != 0 {
		t.Errorf("ReconcileWechat after it = %d, %v; want nothing to do", n, err)
	}
}

func TestReconcileWechatRecomputesChangedChatsAndDropsGoneOnes(t *testing.T) {
	fx := newTLFixture(t)
	fx.addMessage(wxtMom, 1, wxtMom, fx.local("2026-09-15 10:00"), "text")
	fx.addMessage(wxtGroup, 1, wxtAunt, fx.local("2026-09-16 10:00"), "text")
	wxtBuild(t, fx)
	// A row stored while no hook was set (WeChat re-synced the chat).
	fx.addMessage(wxtMom, 2, wxtMom, fx.local("2026-09-15 10:10"), "text")
	// A chat an earlier build saw, whose messages are gone from wechat.db.
	gone := fx.local("2026-09-20 10:00").Unix()
	for _, q := range []string{
		`INSERT INTO chat_marks (chat_id, messages, last_local_id, last_at) VALUES ('wxid_test_gone', 1, 1, ?)`,
		`INSERT INTO segments (chat_id, start_local_id, end_local_id, day, end_day, start_at, end_at, kind, total)
			VALUES ('wxid_test_gone', 1, 1, '2026-09-20', '2026-09-20', ?1, ?1, 'private', 1)`,
		`INSERT INTO chat_days (chat_id, day, kind, total, first_at, last_at, segments, big_segments)
			VALUES ('wxid_test_gone', '2026-09-20', 'private', 1, ?1, ?1, 1, 0)`,
		`INSERT INTO days (day, wx_total, wx_private, wx_private_chats, updated_at) VALUES ('2026-09-20', 1, 1, 1, ?)`,
	} {
		if _, err := fx.idx.DB().Exec(q, gone); err != nil {
			t.Fatal(err)
		}
	}
	n, err := fx.b.ReconcileWechat(context.Background())
	if err != nil || n != 2 {
		t.Fatalf("ReconcileWechat = %d, %v; want 2 chats (the changed one and the gone one)", n, err)
	}
	if got := fx.dump(`SELECT chat_id, total FROM segments ORDER BY chat_id`); got != "1001@chatroom|1\nwxid_test_mom|2" {
		t.Errorf("segments = %q", got)
	}
	if got := fx.dump(`SELECT chat_id, messages FROM chat_marks ORDER BY chat_id`); got != "1001@chatroom|1\nwxid_test_mom|2" {
		t.Errorf("chat_marks = %q", got)
	}
	if _, ok := fx.day("2026-09-20"); ok || fx.count(`SELECT count(*) FROM chat_days WHERE chat_id = 'wxid_test_gone'`) != 0 {
		t.Errorf("the gone chat's day and rows are still there")
	}
	if got := fx.dump(`SELECT wx_total FROM days WHERE day = '2026-09-15'`); got != "2" {
		t.Errorf("2026-09-15 wx_total = %q, want 2", got)
	}
	if n, err := fx.b.ReconcileWechat(context.Background()); err != nil || n != 0 {
		t.Errorf("a second ReconcileWechat = %d, %v; want nothing to do", n, err)
	}
}

func TestWechatDueOnANewSelfAndOncePerFinishedReread(t *testing.T) {
	fx := newTLFixture(t)
	dir := t.TempDir()
	ws, err := wechat.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	fx.wx = WechatState{On: true, Store: ws}
	if _, err := ws.InsertMessages([]wechat.Message{
		{ChatID: wxtMom, LocalID: 1, Sender: wxtMe, SentAt: fx.local("2026-09-15 10:00"), Kind: "text", Text: "x"},
		{ChatID: wxtMom, LocalID: 2, Sender: wxtMom, SentAt: fx.local("2026-09-15 10:01"), Kind: "text", Text: "x"},
	}); err != nil {
		t.Fatal(err)
	}
	due := func() string {
		t.Helper()
		reason, err := fx.b.WechatDue()
		if err != nil {
			t.Fatal(err)
		}
		return reason
	}
	wxtBuild(t, fx)
	if r := due(); r != "" {
		t.Fatalf("after the build: WechatDue = %q, want nothing", r)
	}

	wxtSetSelf(t, ws)
	if r := due(); r != ReasonSelf {
		t.Fatalf("the self wxid became known: WechatDue = %q, want %q", r, ReasonSelf)
	}
	// Until the rebuild, a change is cut with the self the index was built with.
	hook := wxtHook(ws)
	if _, err := ws.InsertMessages([]wechat.Message{{ChatID: wxtMom, LocalID: 3, Sender: wxtMe,
		SentAt: fx.local("2026-09-20 10:00"), Kind: "text", Text: "x"}}); err != nil {
		t.Fatal(err)
	}
	wxtApply(t, fx, hook())
	if got := fx.dump(`SELECT DISTINCT coalesce(mine, 'NULL') FROM segments`); got != "NULL" {
		t.Errorf("segments mine after an apply = %q, want all NULL (self unknown when built)", got)
	}
	if err := fx.b.ResetWechat(ReasonSelf); err != nil {
		t.Fatal(err)
	}
	wxtBuild(t, fx)
	if r := due(); r != "" || fx.meta(MetaSelf) != wxtMe {
		t.Fatalf("after the rebuild: WechatDue = %q, self_wxid %q", r, fx.meta(MetaSelf))
	}

	// The history re-read finishes (the syncer marks it done).
	raw, err := sql.Open("sqlite", filepath.Join(dir, "wechat.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`UPDATE media_schema_meta SET value = 'done'`); err != nil {
		t.Fatal(err)
	}
	if r := due(); r != ReasonBackfill {
		t.Fatalf("a finished re-read: WechatDue = %q, want %q", r, ReasonBackfill)
	}
	if err := fx.b.ResetWechat(ReasonBackfill); err != nil {
		t.Fatal(err)
	}
	wxtBuild(t, fx)
	if r := due(); r != "" {
		t.Errorf("the same re-read again: WechatDue = %q, want nothing", r)
	}
	fx.wx = WechatState{On: true}
	if r := due(); r != "" {
		t.Errorf("without a store: WechatDue = %q, want nothing", r)
	}
}

func TestResetWechatKeepsThePhotoSide(t *testing.T) {
	fx := newTLFixture(t)
	fx.addPhoto("p1", fx.local("2026-09-15 09:00"))
	fx.addMessage(wxtMom, 1, wxtMom, fx.local("2026-09-15 10:00"), "text")
	fx.addMessage(wxtMom, 2, wxtMe, fx.local("2026-09-16 10:00"), "text")
	wxtSetSelf(t, fx.wc)
	fx.refresh(false)
	wxtBuild(t, fx)
	if err := fx.b.ResetWechat(ReasonSelf); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"segments", "chat_days", "chat_marks"} {
		if n := fx.count(`SELECT count(*) FROM ` + table); n != 0 {
			t.Errorf("%s has %d rows after ResetWechat", table, n)
		}
	}
	if got := wxtState(fx); got != "\n--\n\n--\n2026-09-15|1|0|<nil>|0|<nil>|0|<nil>|0|0\n--\n" {
		t.Errorf("after ResetWechat:\n%s\nwant only the photo day, its WeChat columns cleared", got)
	}
	if fx.meta(MetaState) != StateBuilding || fx.meta(MetaWechatDoneFrom) != "" || fx.meta(MetaRebuildReason) != ReasonSelf ||
		fx.meta(MetaSelf) != wxtMe {
		t.Errorf("meta after ResetWechat:\n%s", fx.dump(`SELECT key, value FROM meta ORDER BY key`))
	}
}

func TestWechatSideLogsNoNamesIdsOrText(t *testing.T) {
	fx := newTLFixture(t)
	logs := fx.captureLog()
	fx.addMessages(
		wechat.Message{ChatID: "marker@chatroom", LocalID: 1, Sender: "wxid_test_marker", SentAt: fx.local("2026-09-15 10:00"), Kind: "text", Text: "标记关键词"},
		wechat.Message{ChatID: "wxid_test_marker", LocalID: 1, Sender: "wxid_test_marker", SentAt: fx.local("2026-09-15 11:00"), Kind: "text", Text: "测试妈妈"},
	)
	if err := fx.wc.SetSelf("wxid_test_marker"); err != nil {
		t.Fatal(err)
	}
	wxtBuild(t, fx)
	hook := wxtHook(fx.wc)
	fx.addMessage("marker@chatroom", 2, "wxid_test_marker", fx.local("2026-09-15 10:05"), "text")
	wxtApply(t, fx, hook())
	fx.wc.SetOnChanged(nil)
	fx.addMessage("wxid_test_marker", 2, "wxid_test_marker", fx.local("2026-09-15 11:05"), "text")
	if _, err := fx.b.ReconcileWechat(context.Background()); err != nil {
		t.Fatal(err)
	}
	broken, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	broken.Close()
	fx.wx = WechatState{On: true, Store: broken}
	_, rerr := fx.b.ReconcileWechat(context.Background())
	aerr := fx.b.ApplyWechatChanges(context.Background(), []wechat.Change{{ChatID: "marker@chatroom", MinAt: 1, MaxAt: 2}})
	if rerr == nil || aerr == nil {
		t.Fatalf("a closed store: ReconcileWechat %v, ApplyWechatChanges %v; want errors", rerr, aerr)
	}
	out := logs.String() + "\n" + rerr.Error() + "\n" + aerr.Error()
	if !strings.Contains(out, "timeline: build: month 2026-09 done (2 messages)") {
		t.Errorf("log lacks the month line:\n%s", out)
	}
	for _, marker := range []string{"测试妈妈", "wxid_test_marker", "marker@chatroom", "标记关键词"} {
		if strings.Contains(out, marker) {
			t.Errorf("log or errors hold %q:\n%s", marker, out)
		}
	}
}
