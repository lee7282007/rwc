package wechat

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestIsSelf(t *testing.T) {
	for _, c := range []struct {
		sender, account string
		want            bool
	}{
		{"wxid_me", "wxid_me", true},
		{"wxid_me", "wxid_me_1a2b", true},
		{"wxid_m", "wxid_me_1a2b", false},
		{"wxid_friend", "wxid_me_1a2b", false},
		{"", "wxid_me_1a2b", false},
	} {
		if got := IsSelf(c.sender, c.account); got != c.want {
			t.Errorf("IsSelf(%q, %q) = %v, want %v", c.sender, c.account, got, c.want)
		}
	}
}

// addLinkedFile records an imported file of the given version and links it to
// a message.
func addLinkedFile(t *testing.T, s *Store, chatID string, localID int64, sha, rel, kind, variant, month string) {
	t.Helper()
	if err := s.UpsertMediaAsset(MediaAsset{SHA256: sha, RelPath: rel, MIME: "application/octet-stream", Kind: kind, Size: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMediaSourceMetadata("/src/"+sha, sha, 1, 1, "imported", MediaSource{Variant: variant, Month: month}); err != nil {
		t.Fatal(err)
	}
	if localID > 0 {
		if err := s.LinkMessageMedia(chatID, localID, sha, "file_key"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMessageMediaIncludesVersion(t *testing.T) {
	s := testStore(t)
	addLinkedFile(t, s, "c", 1, "t1", "t1/t1.dat", "image", "thumb", "2026-09")
	links, err := s.MessageMedia("c", 1)
	if err != nil || len(links) != 1 || links[0].Variant != "thumb" {
		t.Fatalf("MessageMedia = %+v, %v; want the thumb version", links, err)
	}
}

func TestBestLinkPrefersTheMostUsefulVersion(t *testing.T) {
	image, _ := BestLink([]MediaLink{{SHA256: "t", Variant: "thumb"}, {SHA256: "o", Variant: "original"}, {SHA256: "h", Variant: "hd"}})
	if image.SHA256 != "h" {
		t.Fatalf("best image = %+v, want hd", image)
	}
	video, _ := BestLink([]MediaLink{{SHA256: "t", Variant: "thumb"}, {SHA256: "c", Variant: "cover"}, {SHA256: "v", Variant: "original"}})
	if video.SHA256 != "v" {
		t.Fatalf("best video = %+v, want the video itself", video)
	}
	if _, ok := BestLink(nil); ok {
		t.Fatal("BestLink(nil) reported a link")
	}
}

func TestContactAndChatNames(t *testing.T) {
	s := testStore(t)
	if err := s.UpsertContacts([]Contact{{WxID: "wxid_friend", Remark: "老王", Nick: "小王"}, {WxID: "wxid_a", Nick: "阿三"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertChats([]Chat{{ID: "100@chatroom", DisplayName: "项目群", LastAt: time.Unix(1, 0)}}); err != nil {
		t.Fatal(err)
	}
	names, err := s.ContactNames([]string{"wxid_friend", "wxid_a", "wxid_nobody"})
	if err != nil || names["wxid_friend"] != "老王" || names["wxid_a"] != "阿三" || names["wxid_nobody"] != "" {
		t.Fatalf("ContactNames = %v, %v", names, err)
	}
	chats, err := s.ChatNames([]string{"100@chatroom"})
	if err != nil || chats["100@chatroom"] != "项目群" {
		t.Fatalf("ChatNames = %v, %v", chats, err)
	}
}

func TestMessageHint(t *testing.T) {
	s := testStore(t)
	if err := s.UpsertMediaHint("c", 1, MediaHint{Kind: "voice", DurationMS: 12000}); err != nil {
		t.Fatal(err)
	}
	hint, ok, err := s.MessageHint("c", 1)
	if err != nil || !ok || hint.Kind != "voice" || hint.DurationMS != 12000 {
		t.Fatalf("MessageHint = %+v, %v, %v", hint, ok, err)
	}
	if _, ok, err := s.MessageHint("c", 2); err != nil || ok {
		t.Fatalf("MessageHint(missing) = %v, %v", ok, err)
	}
}

// A chat's media list has one entry per message (its most useful version),
// then images known only to belong to the chat, in time order.
func TestChatMediaItems(t *testing.T) {
	s := testStore(t)
	sep := time.Date(2026, 9, 20, 14, 3, 0, 0, time.Local)
	if _, err := s.InsertMessages([]Message{
		{ChatID: "c", LocalID: 5, Kind: "app", Text: "[文件] 报价单.pdf", SentAt: sep},
		{ChatID: "c", LocalID: 6, Kind: "image", Text: "[图片]", SentAt: sep.Add(time.Minute)},
		{ChatID: "c", LocalID: 7, Kind: "image", Text: "[图片]", SentAt: sep.AddDate(0, -2, 0)},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMediaHint("c", 5, MediaHint{Kind: "file", FileName: "报价单.pdf"}); err != nil {
		t.Fatal(err)
	}
	addLinkedFile(t, s, "c", 5, "f5", "f5/f5.pdf", "file", "original", "2026-09")
	addLinkedFile(t, s, "c", 6, "t6", "t6/t6.dat", "image", "thumb", "2026-09")
	addLinkedFile(t, s, "c", 6, "o6", "o6/o6.dat", "image", "original", "2026-09")
	addLinkedFile(t, s, "c", 7, "o7", "o7/o7.dat", "image", "original", "2026-07")
	addLinkedFile(t, s, "c", 0, "chat", "ch/chat.dat", "image", "hd", "2026-09")
	if err := s.ReplaceChatMedia([]ChatMedia{{ChatID: "c", SHA256: "chat"}}); err != nil {
		t.Fatal(err)
	}

	from := time.Date(2026, 9, 1, 0, 0, 0, 0, time.Local)
	items, err := s.ChatMediaItems("c", "", from, time.Time{}, 100, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("items = %+v, want the file, image #6's original and the chat-level image", items)
	}
	if items[0].LocalID != 0 || items[0].RelPath != "ch/chat.dat" || items[0].Month != "2026-09" {
		t.Fatalf("first item = %+v, want the chat-level image dated at its month's start", items[0])
	}
	if items[1].LocalID != 5 || items[1].FileName != "报价单.pdf" {
		t.Fatalf("second item = %+v, want the file", items[1])
	}
	if items[2].LocalID != 6 || items[2].RelPath != "o6/o6.dat" {
		t.Fatalf("third item = %+v, want image #6's original", items[2])
	}

	images, err := s.ChatMediaItems("c", "image", from, time.Time{}, 100, time.Local)
	if err != nil || len(images) != 2 {
		t.Fatalf("image items = %+v, %v; want two", images, err)
	}
	if n, err := s.ChatMediaCount("c", from, time.Time{}, time.Local); err != nil || n != 1 {
		t.Fatalf("ChatMediaCount = %d, %v; want 1", n, err)
	}
	if n, err := s.ChatMediaCount("c", time.Time{}, from.AddDate(0, 0, -1), time.Local); err != nil || n != 0 {
		t.Fatalf("ChatMediaCount before September = %d, %v; want 0", n, err)
	}
}

// Chat-level images are dated by chatImageMonthSQL, at their month's first
// second in the zone the caller passes (the home zone), never time.Local:
// with the Mac on New York time an April query leaves out March. An image
// whose only source waits for a re-read (pending_decode) is dated too; of
// two valid months the earlier wins; one with no valid month is never listed.
func TestChatLevelMediaUsesTheZoneAndTheEarliestValidMonth(t *testing.T) {
	sh := volumesMacNewYork(t)
	s := testStore(t)
	var chat []ChatMedia
	for _, sha := range []string{"mar", "apr", "pend", "two", "bad"} {
		if err := s.UpsertMediaAsset(MediaAsset{SHA256: sha, RelPath: "cl/" + sha + ".jpg", MIME: "image/jpeg", Kind: "image", Size: 1}); err != nil {
			t.Fatal(err)
		}
		chat = append(chat, ChatMedia{ChatID: "c", SHA256: sha})
	}
	for _, src := range []struct{ path, sha, status, month string }{
		{"/src/mar", "mar", "imported", "2025-03"},
		{"/src/apr", "apr", "imported", "2025-04"},
		{"/src/pend", "pend", "pending_decode", "2025-04"},
		{"/src/two-a", "two", "imported", "2025-05"},
		{"/src/two-b", "two", "imported", "2025-04"},
		{"/src/bad-a", "bad", "imported", "2025-13"},
		{"/src/bad-b", "bad", "imported", "2025-4"},
		{"/src/bad-c", "bad", "imported", ""},
	} {
		if err := s.SetMediaSourceMetadata(src.path, src.sha, 1, 1, src.status, MediaSource{Variant: "original", Month: src.month}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.ReplaceChatMedia(chat); err != nil {
		t.Fatal(err)
	}
	month := func(m time.Month) (time.Time, time.Time) {
		start := time.Date(2025, m, 1, 0, 0, 0, 0, sh)
		return start, start.AddDate(0, 1, 0).Add(-time.Second)
	}
	listed := func(m time.Month) string {
		t.Helper()
		from, to := month(m)
		items, err := s.ChatMediaItems("c", "image", from, to, 100, sh)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, it := range items {
			if !it.SentAt.Equal(from) {
				t.Errorf("%s is dated %v, want %v (its month's first second in the home zone)", it.RelPath, it.SentAt, from)
			}
			got = append(got, it.Month+" "+it.RelPath)
		}
		sort.Strings(got)
		return strings.Join(got, ",")
	}
	if got, want := listed(time.April), "2025-04 cl/apr.jpg,2025-04 cl/pend.jpg,2025-04 cl/two.jpg"; got != want {
		t.Errorf("April = %q, want %q", got, want)
	}
	if got, want := listed(time.March), "2025-03 cl/mar.jpg"; got != want {
		t.Errorf("March = %q, want %q", got, want)
	}
	if got := listed(time.May); got != "" {
		t.Errorf("May = %q, want nothing (the earlier of two months wins)", got)
	}
	from, to := month(time.April)
	if n, err := s.ChatMediaCount("c", from, to, sh); err != nil || n != 3 {
		t.Errorf("ChatMediaCount(April) = %d, %v; want 3", n, err)
	}
}

// LinkSummary counts each kind's media messages and how many have a file.
func TestLinkSummary(t *testing.T) {
	s := testStore(t)
	for localID, kind := range map[int64]string{1: "image", 2: "image", 3: "file"} {
		if err := s.UpsertMediaHint("c", localID, MediaHint{Kind: kind}); err != nil {
			t.Fatal(err)
		}
	}
	addLinkedFile(t, s, "c", 1, "i1", "i1/i1.jpg", "image", "original", "2026-09")
	got, err := s.LinkSummary()
	if err != nil {
		t.Fatal(err)
	}
	if got["image"] != (LinkCount{Linked: 1, Total: 2, Original: 1, Missing: 1}) || got["file"] != (LinkCount{Linked: 0, Total: 1, Missing: 1}) {
		t.Fatalf("LinkSummary = %+v", got)
	}
}

// LinkSummary tells a message whose Mac copy is the original (or HD) from one
// that only has a thumbnail or video cover, and from one with no file at all.
// A message counts by its best linked version, however many it has.
func TestLinkSummarySplitsOriginalFromThumbnailOnly(t *testing.T) {
	s := testStore(t)
	for localID, kind := range map[int64]string{
		1: "image", 2: "image", 3: "image", 4: "image", 5: "image", 6: "image",
		11: "video", 12: "video", 13: "video", 14: "video", 15: "video",
		21: "file", 22: "file",
	} {
		if err := s.UpsertMediaHint("c", localID, MediaHint{Kind: kind}); err != nil {
			t.Fatal(err)
		}
	}
	// Images: 1 original, 2 hd, 3 thumbnail only, 4 thumbnail and original,
	// 5 thumbnail and hd, 6 nothing.
	addLinkedFile(t, s, "c", 1, "i1", "i1/i1.jpg", "image", "original", "2026-09")
	addLinkedFile(t, s, "c", 2, "i2h", "i2/i2_h.jpg", "image", "hd", "2026-09")
	addLinkedFile(t, s, "c", 3, "i3t", "i3/i3_t.jpg", "image", "thumb", "2026-09")
	addLinkedFile(t, s, "c", 4, "i4t", "i4/i4_t.jpg", "image", "thumb", "2026-09")
	addLinkedFile(t, s, "c", 4, "i4", "i4/i4.jpg", "image", "original", "2026-09")
	addLinkedFile(t, s, "c", 5, "i5t", "i5/i5_t.jpg", "image", "thumb", "2026-09")
	addLinkedFile(t, s, "c", 5, "i5h", "i5/i5_h.jpg", "image", "hd", "2026-09")
	// Videos: 11 the video and its cover, 12 cover only, 13 thumbnail only,
	// 14 cover and thumbnail, 15 nothing.
	addLinkedFile(t, s, "c", 11, "v11", "v11/v11.mp4", "video", "original", "2026-09")
	addLinkedFile(t, s, "c", 11, "v11c", "v11/v11.jpg", "video", "cover", "2026-09")
	addLinkedFile(t, s, "c", 12, "v12c", "v12/v12.jpg", "video", "cover", "2026-09")
	addLinkedFile(t, s, "c", 13, "v13t", "v13/v13_thumb.jpg", "video", "thumb", "2026-09")
	addLinkedFile(t, s, "c", 14, "v14c", "v14/v14.jpg", "video", "cover", "2026-09")
	addLinkedFile(t, s, "c", 14, "v14t", "v14/v14_thumb.jpg", "video", "thumb", "2026-09")
	// Files: 21 linked, 22 nothing.
	addLinkedFile(t, s, "c", 21, "f21", "f21/f21.pdf", "file", "original", "2026-09")
	// A file linked to a message that has no media hint must not be counted.
	addLinkedFile(t, s, "c", 99, "stray", "s/s.jpg", "image", "original", "2026-09")

	got, err := s.LinkSummary()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]LinkCount{
		"image": {Linked: 5, Total: 6, Original: 4, ThumbOnly: 1, Missing: 1},
		"video": {Linked: 4, Total: 5, Original: 1, ThumbOnly: 3, Missing: 1},
		"file":  {Linked: 1, Total: 2, Original: 1, ThumbOnly: 0, Missing: 1},
	}
	if len(got) != len(want) {
		t.Fatalf("LinkSummary = %+v, want kinds %v", got, want)
	}
	for kind, w := range want {
		if got[kind] != w {
			t.Errorf("LinkSummary[%s] = %+v, want %+v", kind, got[kind], w)
		}
	}
}

// A decoder change queues every image for re-reading (pending_decode) while
// its links stay. Until the walk gets to a file, its version must still read
// as it did: a message with only a thumbnail is thumbnail-only, not an
// original, in the status counts and in what the MCP views show.
func TestLinkSummaryKeepsVersionsWhileImagesAwaitReread(t *testing.T) {
	s := testStore(t)
	for localID, kind := range map[int64]string{1: "image", 2: "image", 3: "image", 4: "image", 11: "video", 12: "video"} {
		if err := s.UpsertMediaHint("c", localID, MediaHint{Kind: kind}); err != nil {
			t.Fatal(err)
		}
	}
	// Images: 1 thumbnail only, 2 original, 3 thumbnail and hd, 4 nothing.
	addLinkedFile(t, s, "c", 1, "i1t", "i1/i1_t.jpg", "image", "thumb", "2026-09")
	addLinkedFile(t, s, "c", 2, "i2", "i2/i2.jpg", "image", "original", "2026-09")
	addLinkedFile(t, s, "c", 3, "i3t", "i3/i3_t.jpg", "image", "thumb", "2026-09")
	addLinkedFile(t, s, "c", 3, "i3h", "i3/i3_h.jpg", "image", "hd", "2026-09")
	// Videos are not decoded, so the flip leaves them: 11 the video, 12 cover only.
	addLinkedFile(t, s, "c", 11, "v11", "v11/v11.mp4", "video", "original", "2026-09")
	addLinkedFile(t, s, "c", 12, "v12c", "v12/v12.jpg", "video", "cover", "2026-09")

	want := map[string]LinkCount{
		"image": {Linked: 3, Total: 4, Original: 2, ThumbOnly: 1, Missing: 1},
		"video": {Linked: 2, Total: 2, Original: 1, ThumbOnly: 1, Missing: 0},
	}
	check := func(when string) {
		t.Helper()
		got, err := s.LinkSummary()
		if err != nil {
			t.Fatal(err)
		}
		for kind, w := range want {
			if got[kind] != w {
				t.Errorf("%s: LinkSummary[%s] = %+v, want %+v", when, kind, got[kind], w)
			}
		}
		links, err := s.MessageMedia("c", 1)
		if err != nil || len(links) != 1 || links[0].Variant != "thumb" {
			t.Errorf("%s: MessageMedia(1) = %+v, %v; want the thumb version", when, links, err)
		}
	}
	check("before the flip")

	// What ImportOnce does when the decoder changed: every image without a
	// result for the current decoder waits to be read again.
	if err := s.prepareImageDecode(); err != nil {
		t.Fatal(err)
	}
	var pending int
	if err := s.db.QueryRow(`SELECT count(*) FROM media_sources WHERE scan_status='pending_decode'`).Scan(&pending); err != nil || pending != 4 {
		t.Fatalf("pending_decode sources = %d, %v; want the 4 image sources", pending, err)
	}
	check("while the images await a re-read")
}

// A link whose file has no recorded version counts as an original, as the MCP
// view names it: voice messages are linked from the media database, with no
// media_sources row.
func TestLinkSummaryCountsALinkWithNoRecordedVersionAsOriginal(t *testing.T) {
	s := testStore(t)
	for _, localID := range []int64{1, 2} {
		if err := s.UpsertMediaHint("c", localID, MediaHint{Kind: "voice"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UpsertMediaAsset(MediaAsset{SHA256: "v1", RelPath: "v1/v1.silk", MIME: "audio/silk", Kind: "voice", Size: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkMessageMedia("c", 1, "v1", "voice_id"); err != nil {
		t.Fatal(err)
	}
	got, err := s.LinkSummary()
	if err != nil {
		t.Fatal(err)
	}
	if want := (LinkCount{Linked: 1, Total: 2, Original: 1, ThumbOnly: 0, Missing: 1}); got["voice"] != want {
		t.Fatalf("LinkSummary[voice] = %+v, want %+v", got["voice"], want)
	}
}

// The status JSON keeps the earlier linked/total keys beside the new ones.
func TestLinkCountJSONKeepsLinkedAndTotal(t *testing.T) {
	raw, err := json.Marshal(LinkCount{Linked: 5, Total: 8, Original: 3, ThumbOnly: 2, Missing: 3})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]int
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"linked": 5, "total": 8, "original": 3, "thumb_only": 2, "missing": 3}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %d, want %d (json %s)", k, got[k], v, raw)
		}
	}
}

// variantOf looks sources up by content hash in many queries; without an
// index each lookup scans the table, and the OCR candidate list took 8.8 s on
// real data instead of 70 ms.
func TestOpenStoreIndexesMediaSourcesByHash(t *testing.T) {
	s := testStore(t)
	var plan string
	rows, err := s.db.Query(`EXPLAIN QUERY PLAN SELECT variant FROM media_sources WHERE sha256=?`, "x")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail + ";"
	}
	if !strings.Contains(plan, "USING INDEX") {
		t.Fatalf("media_sources lookup by sha256 = %q, want an index search", plan)
	}
}

// LinkSummary runs on every status poll over every media hint: its lookups
// must go through indexes, never scan message_media or media_sources once per
// hint.
func TestLinkSummaryUsesIndexes(t *testing.T) {
	s := testStore(t)
	rows, err := s.db.Query(`EXPLAIN QUERY PLAN ` + linkSummarySQL)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	for _, detail := range plan {
		if strings.HasPrefix(detail, "SCAN") && !strings.HasPrefix(detail, "SCAN h") {
			t.Errorf("LinkSummary plan scans %q, want index searches: %q", detail, plan)
		}
	}
	joined := strings.Join(plan, ";")
	if !strings.Contains(joined, "SEARCH mm USING") || !strings.Contains(joined, "SEARCH s USING INDEX media_sources_sha256") {
		t.Errorf("LinkSummary plan = %q, want searches of message_media and media_sources by index", plan)
	}
}
