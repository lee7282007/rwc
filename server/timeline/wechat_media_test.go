package timeline

import (
	"fmt"
	"testing"

	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/wechat"
)

// wxAsset stores a WeChat file of kind with one imported media_sources row
// per month ("" and malformed months allowed).
func wxAsset(t *testing.T, s *wechat.Store, sha, kind string, months ...string) {
	t.Helper()
	if err := s.UpsertMediaAsset(wechat.MediaAsset{SHA256: sha, RelPath: "media/" + sha, MIME: "image/jpeg", Kind: kind, Size: 1}); err != nil {
		t.Fatal(err)
	}
	for i, m := range months {
		if err := s.SetMediaSourceMetadata(fmt.Sprintf("/src/%s/%d", sha, i), sha, 1, 1, "imported", wechat.MediaSource{Month: m}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRefreshFindsLibraryPhotosAlsoInWechat(t *testing.T) {
	fx := newTLFixture(t)
	t1, t2 := fx.local("2025-04-03 09:00"), fx.local("2025-04-03 21:00")
	fx.addPhoto("lib1", fx.local("2025-04-03 08:00"), photoChecksum("sha-lib1"))
	fx.addPhoto("lib2", fx.local("2025-04-04 08:00"), photoChecksum("sha-lib2"))
	// The same bytes again, newer and backed up from a second device: the
	// smaller id ("lib0") stands for both, whichever the library lists first.
	fx.addPhoto("lib0", fx.local("2025-04-05 08:00"), photoChecksum("sha-lib1"), func(p *model.Photo) { p.DeviceID = "d2" })
	fx.addMessage("wxid_test_mom", 7, "wxid_test_mom", t1, "image")
	fx.addMessage("1001@chatroom", 3, "wxid_test_aunt", t2, "image")
	fx.addMessage("wxid_test_mom", 8, "wxid_test_mom", t2, "image")
	fx.addMessage("gh_test_news", 1, "gh_test_news", t2, "image")
	for _, l := range []wechat.MediaRef{
		{ChatID: "wxid_test_mom", LocalID: 7, SHA256: "sha-lib1"},  // a private chat
		{ChatID: "1001@chatroom", LocalID: 3, SHA256: "sha-lib1"},  // a group
		{ChatID: "wxid_test_mom", LocalID: 8, SHA256: "sha-other"}, // not a library photo
		{ChatID: "gh_test_news", LocalID: 1, SHA256: "sha-lib1"},   // an official account: not counted
		{ChatID: "wxid_test_mom", LocalID: 99, SHA256: "sha-lib2"}, // no such message
	} {
		if err := fx.wc.LinkMessageMedia(l.ChatID, l.LocalID, l.SHA256, "file_key"); err != nil {
			t.Fatal(err)
		}
	}
	wxAsset(t, fx.wc, "sha-lib2", "image", "2025-04")
	wxAsset(t, fx.wc, "sha-u1", "image", "2025-05", "2025-03")    // the earliest valid month counts
	wxAsset(t, fx.wc, "sha-u2", "image", "", "2025-13", "2025-4") // no valid month: not counted
	wxAsset(t, fx.wc, "sha-u3", "image", "2025-03")               // in the group
	wxAsset(t, fx.wc, "sha-u4", "image", "2025-03")               // a second one in the private chat
	wxAsset(t, fx.wc, "sha-u5", "image", "2025-03")               // in a system chat: not counted
	wxAsset(t, fx.wc, "sha-v1", "video", "2025-03")               // not an image
	if err := fx.wc.ReplaceChatMedia([]wechat.ChatMedia{
		{ChatID: "wxid_test_mom", SHA256: "sha-lib2"}, {ChatID: "wxid_test_mom", SHA256: "sha-u1"},
		{ChatID: "wxid_test_mom", SHA256: "sha-u2"}, {ChatID: "1001@chatroom", SHA256: "sha-u3"},
		{ChatID: "wxid_test_mom", SHA256: "sha-u4"}, {ChatID: "weixin", SHA256: "sha-u5"},
		{ChatID: "wxid_test_mom", SHA256: "sha-v1"},
	}); err != nil {
		t.Fatal(err)
	}
	rep := fx.refresh(false)
	if !rep.MediaRebuilt {
		t.Fatalf("first refresh = %+v; want the WeChat media tables built", rep)
	}
	if got, want := fmt.Sprint(rep.Windows), fmt.Sprint([]wechat.Change{
		{ChatID: "1001@chatroom", MinAt: t2.Unix(), MaxAt: t2.Unix()},
		{ChatID: "wxid_test_mom", MinAt: t1.Unix(), MaxAt: t1.Unix()},
	}); got != want {
		t.Errorf("Windows = %s, want %s", got, want)
	}
	if got, want := fx.dump(`SELECT photo_id, chat_id, local_id, sent_at FROM photo_wechat ORDER BY chat_id`),
		fmt.Sprintf("lib0|1001@chatroom|3|%d\nlib0|wxid_test_mom|7|%d", t2.Unix(), t1.Unix()); got != want {
		t.Errorf("photo_wechat:\n%s\nwant:\n%s", got, want)
	}
	if got := fx.dump(`SELECT photo_id, chat_id FROM photo_chat_media`); got != "lib2|wxid_test_mom" {
		t.Errorf("photo_chat_media = %q", got)
	}
	if got := fx.dump(`SELECT month, chat_id, images FROM undated_media ORDER BY chat_id`); got != "2025-03|1001@chatroom|1\n2025-03|wxid_test_mom|2" {
		t.Errorf("undated_media = %q; want u1 and u4 in the private chat, u3 in the group", got)
	}
	if got := fx.dump(`SELECT moment_id, shared FROM moments ORDER BY moment_id`); got != "m:lib0|1\nm:lib1|0\nm:lib2|1" {
		t.Errorf("moments.shared = %q", got)
	}
	if fx.meta(MetaWechatMediaRows) != "5:7" {
		t.Errorf("wechat_media_rows = %q, want 5:7", fx.meta(MetaWechatMediaRows))
	}

	if rep := fx.refresh(false); rep.MediaRebuilt || len(rep.Windows) != 0 {
		t.Errorf("second refresh = %+v; want no rebuild while the row counts stand", rep)
	}

	t3 := fx.local("2025-04-06 10:00")
	fx.addMessage("wxid_test_mom", 9, "wxid_test_mom", t3, "image")
	if err := fx.wc.LinkMessageMedia("wxid_test_mom", 9, "sha-lib2", "file_key"); err != nil {
		t.Fatal(err)
	}
	rep = fx.refresh(false)
	if !rep.MediaRebuilt || fmt.Sprint(rep.Windows) != fmt.Sprint([]wechat.Change{{ChatID: "wxid_test_mom", MinAt: t3.Unix(), MaxAt: t3.Unix()}}) {
		t.Errorf("after a new link: %+v; want a rebuild and one window on the new message", rep)
	}

	// Without a store the tables stay as they are.
	fx.wx = WechatState{On: true, Starting: true}
	fx.addPhoto("lib3", fx.local("2025-04-07 08:00"))
	if rep := fx.refresh(false); rep.MediaRebuilt || fx.count(`SELECT count(*) FROM photo_wechat`) != 3 {
		t.Errorf("without a store: %+v, %d photo_wechat rows; want the tables kept", rep, fx.count(`SELECT count(*) FROM photo_wechat`))
	}
}
