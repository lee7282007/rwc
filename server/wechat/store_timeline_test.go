package wechat

import (
	"fmt"
	"sort"
	"testing"
	"time"
)

// tlAsset stores an asset of kind with one media_sources row per month, each
// with the scan status given in the same position of statuses ("imported"
// when statuses is shorter).
func tlAsset(t *testing.T, s *Store, sha, kind string, months []string, statuses ...string) {
	t.Helper()
	if err := s.UpsertMediaAsset(MediaAsset{SHA256: sha, RelPath: "media/" + sha, MIME: "application/octet-stream", Kind: kind, Size: 1}); err != nil {
		t.Fatal(err)
	}
	for i, m := range months {
		status := "imported"
		if i < len(statuses) {
			status = statuses[i]
		}
		if err := s.SetMediaSourceMetadata(fmt.Sprintf("/src/%s/%d", sha, i), sha, 1, 1, status, MediaSource{Month: m}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMessageMediaLinksReadsEveryRow(t *testing.T) {
	s := testStore(t)
	for _, l := range []MediaRef{{"wxid_test_mom", 7, "sha-a"}, {"1001@chatroom", 3, "sha-a"}, {"wxid_test_mom", 8, "sha-b"}} {
		if err := s.LinkMessageMedia(l.ChatID, l.LocalID, l.SHA256, "file_key"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`INSERT INTO message_media (chat_id, local_id, sha256, match_method) VALUES (NULL, 9, 'sha-c', 'file_key')`); err != nil {
		t.Fatal(err)
	}
	got, err := s.MessageMediaLinks()
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, r := range got {
		keys = append(keys, fmt.Sprintf("%s/%d/%s", r.ChatID, r.LocalID, r.SHA256))
	}
	sort.Strings(keys)
	want := "[1001@chatroom/3/sha-a wxid_test_mom/7/sha-a wxid_test_mom/8/sha-b]"
	if fmt.Sprint(keys) != want {
		t.Fatalf("MessageMediaLinks = %v, want %s (the NULL chat row skipped)", keys, want)
	}
}

func TestChatMediaImagesDatesEachImageByItsEarliestValidMonth(t *testing.T) {
	s := testStore(t)
	tlAsset(t, s, "sha-two", "image", []string{"2025-05", "2025-03"})                                   // the earlier month wins
	tlAsset(t, s, "sha-pending", "image", []string{"2025-06", "2025-02"}, "imported", "pending_decode") // any scan status counts
	tlAsset(t, s, "sha-bad", "image", []string{"2025-00", "2025-13", "2025-4", "", "2025-04-01"})
	tlAsset(t, s, "sha-mixed", "image", []string{"", "2024-12"})
	tlAsset(t, s, "sha-video", "video", []string{"2025-01"})
	if err := s.ReplaceChatMedia([]ChatMedia{
		{ChatID: "wxid_test_mom", SHA256: "sha-two"}, {ChatID: "wxid_test_mom", SHA256: "sha-pending"},
		{ChatID: "wxid_test_mom", SHA256: "sha-bad"}, {ChatID: "1001@chatroom", SHA256: "sha-mixed"},
		{ChatID: "wxid_test_mom", SHA256: "sha-video"}, {ChatID: "wxid_test_mom", SHA256: "sha-no-asset"},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ChatMediaImages()
	if err != nil {
		t.Fatal(err)
	}
	months := map[string]string{}
	for _, c := range got {
		months[c.ChatID+"/"+c.SHA256] = c.Month
	}
	want := map[string]string{
		"wxid_test_mom/sha-two":     "2025-03",
		"wxid_test_mom/sha-pending": "2025-02",
		"wxid_test_mom/sha-bad":     "",
		"1001@chatroom/sha-mixed":   "2024-12",
	}
	if fmt.Sprint(months) != fmt.Sprint(want) {
		t.Fatalf("ChatMediaImages = %v, want %v (videos and rows without an asset left out)", months, want)
	}
}

func TestMediaRowCountsAndMessageSentAt(t *testing.T) {
	s := testStore(t)
	at := time.Date(2025, 4, 3, 1, 2, 3, 0, time.UTC)
	if _, err := s.InsertMessages([]Message{{ChatID: "wxid_test_mom", LocalID: 7, Sender: "wxid_test_mom", SentAt: at, Kind: "image"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkMessageMedia("wxid_test_mom", 7, "sha-a", "file_key"); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkMessageMedia("wxid_test_mom", 8, "sha-b", "file_key"); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceChatMedia([]ChatMedia{{ChatID: "wxid_test_mom", SHA256: "sha-c"}}); err != nil {
		t.Fatal(err)
	}
	mm, cm, err := s.MediaRowCounts()
	if err != nil || mm != 2 || cm != 1 {
		t.Fatalf("MediaRowCounts = %d, %d, %v; want 2, 1", mm, cm, err)
	}
	sent, ok, err := s.MessageSentAt("wxid_test_mom", 7)
	if err != nil || !ok || sent != at.Unix() {
		t.Fatalf("MessageSentAt(7) = %d, %v, %v; want %d, true", sent, ok, err, at.Unix())
	}
	if _, ok, err := s.MessageSentAt("wxid_test_mom", 8); err != nil || ok {
		t.Fatalf("MessageSentAt(8) = %v, %v; want no message", ok, err)
	}
}

// rowsText is rows as "chat/local_id/sender/sent_at/kind" lines.
func rowsText(rows []MessageRow) string {
	var lines []string
	for _, r := range rows {
		lines = append(lines, fmt.Sprintf("%s/%d/%s/%d/%s", r.ChatID, r.LocalID, r.Sender, r.SentAt, r.Kind))
	}
	return fmt.Sprint(lines)
}

func TestMessageRowsBetweenAndChatMessageRows(t *testing.T) {
	s := testStore(t)
	base := time.Date(2025, 4, 3, 0, 0, 0, 0, time.UTC).Unix()
	at := func(sec int64) time.Time { return time.Unix(base+sec, 0) }
	if _, err := s.InsertMessages([]Message{
		{ChatID: "wxid_test_mom", LocalID: 2, Sender: "wxid_test_mom", Kind: "text", Text: "x", SentAt: at(10)},
		{ChatID: "wxid_test_mom", LocalID: 1, Sender: "wxid_test_me", Kind: "image", Text: "x", SentAt: at(10)},
		{ChatID: "1001@chatroom", LocalID: 5, Sender: "wxid_test_aunt", Kind: "text", Text: "x", SentAt: at(20)},
		{ChatID: "wxid_test_mom", LocalID: 3, Kind: "system", Text: "x", SentAt: at(30)},
		{ChatID: "wxid_test_mom", LocalID: 4, Sender: "wxid_test_mom", Kind: "text", Text: "x", SentAt: at(40)},
		{ChatID: "wxid_test_mom", LocalID: 6, Sender: "wxid_test_mom", Kind: "text", Text: "x", SentAt: at(9)},
	}); err != nil {
		t.Fatal(err)
	}
	// A row stored without sender and kind reads them as "".
	if _, err := s.db.Exec(`INSERT INTO messages (chat_id, local_id, sent_at) VALUES ('wxid_test_mom', 9, ?)`, base+25); err != nil {
		t.Fatal(err)
	}
	got, err := s.MessageRowsBetween(base+10, base+40)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("[1001@chatroom/5/wxid_test_aunt/%d/text wxid_test_mom/1/wxid_test_me/%d/image wxid_test_mom/2/wxid_test_mom/%d/text wxid_test_mom/9//%d/ wxid_test_mom/3//%d/system]",
		base+20, base+10, base+10, base+25, base+30)
	if rowsText(got) != want {
		t.Errorf("MessageRowsBetween = %s\nwant %s (to excluded)", rowsText(got), want)
	}
	got, err = s.ChatMessageRows("wxid_test_mom", base+10, base+40)
	if err != nil {
		t.Fatal(err)
	}
	want = fmt.Sprintf("[wxid_test_mom/1/wxid_test_me/%d/image wxid_test_mom/2/wxid_test_mom/%d/text wxid_test_mom/9//%d/ wxid_test_mom/3//%d/system wxid_test_mom/4/wxid_test_mom/%d/text]",
		base+10, base+10, base+25, base+30, base+40)
	if rowsText(got) != want {
		t.Errorf("ChatMessageRows = %s\nwant %s (both ends included)", rowsText(got), want)
	}
}

func TestMessageBoundsAndChatTallies(t *testing.T) {
	s := testStore(t)
	if _, _, ok, err := s.MessageBounds(); err != nil || ok {
		t.Fatalf("MessageBounds of an empty store = %v, %v; want ok false", ok, err)
	}
	if tallies, err := s.ChatTallies(); err != nil || len(tallies) != 0 {
		t.Fatalf("ChatTallies of an empty store = %v, %v", tallies, err)
	}
	if _, err := s.InsertMessages([]Message{
		{ChatID: "wxid_test_mom", LocalID: 7, Kind: "text", Text: "x", SentAt: time.Unix(1_700_000_300, 0)},
		{ChatID: "wxid_test_mom", LocalID: 3, Kind: "text", Text: "x", SentAt: time.Unix(1_700_000_400, 0)},
		{ChatID: "1001@chatroom", LocalID: 1, Kind: "text", Text: "x", SentAt: time.Unix(1_700_000_100, 0)},
	}); err != nil {
		t.Fatal(err)
	}
	first, last, ok, err := s.MessageBounds()
	if err != nil || !ok || first != 1_700_000_100 || last != 1_700_000_400 {
		t.Fatalf("MessageBounds = %d, %d, %v, %v", first, last, ok, err)
	}
	tallies, err := s.ChatTallies()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]ChatTally{
		"wxid_test_mom": {Messages: 2, LastLocalID: 7, LastAt: 1_700_000_400},
		"1001@chatroom": {Messages: 1, LastLocalID: 1, LastAt: 1_700_000_100},
	}
	if fmt.Sprint(tallies) != fmt.Sprint(want) {
		t.Fatalf("ChatTallies = %v, want %v", tallies, want)
	}
	if one, err := s.ChatTallyOf("wxid_test_mom"); err != nil || one != want["wxid_test_mom"] {
		t.Fatalf("ChatTallyOf = %+v, %v", one, err)
	}
	if none, err := s.ChatTallyOf("wxid_test_nobody"); err != nil || none != (ChatTally{}) {
		t.Fatalf("ChatTallyOf a chat without messages = %+v, %v; want zero", none, err)
	}
}

func TestBackfillStateNamesTheReReadAndItsState(t *testing.T) {
	s := testStore(t)
	if got, err := s.BackfillState(); err != nil || got != mediaHintBackfillKey+"=pending" {
		t.Fatalf("a new store: BackfillState = %q, %v", got, err)
	}
	if err := s.markMediaHintsBackfilled(); err != nil {
		t.Fatal(err)
	}
	if got, err := s.BackfillState(); err != nil || got != mediaHintBackfillKey+"=done" {
		t.Fatalf("after the re-read: BackfillState = %q, %v", got, err)
	}
	if _, err := s.db.Exec(`DELETE FROM media_schema_meta`); err != nil {
		t.Fatal(err)
	}
	if got, err := s.BackfillState(); err != nil || got != "" {
		t.Fatalf("without a marker: BackfillState = %q, %v", got, err)
	}
}
