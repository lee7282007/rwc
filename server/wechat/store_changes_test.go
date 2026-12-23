package wechat

import (
	"fmt"
	"testing"
	"time"
)

// changeCalls installs a SetOnChanged hook on s that records every call.
func changeCalls(s *Store) *[][]Change {
	calls := &[][]Change{}
	s.SetOnChanged(func(c []Change) { *calls = append(*calls, c) })
	return calls
}

// changeBase is the synthetic messages' time base; changeAt is sec seconds after it.
var changeBase = time.Date(2025, 4, 3, 9, 0, 0, 0, time.UTC)

func changeAt(sec int64) time.Time { return changeBase.Add(time.Duration(sec) * time.Second) }

func TestInsertMessagesReportsInsertedRowsPerChat(t *testing.T) {
	s := testStore(t)
	calls := changeCalls(s)
	n, err := s.InsertMessages([]Message{
		{ChatID: "wxid_test_mom", LocalID: 1, Sender: "wxid_test_mom", Kind: "text", Text: "早", SentAt: changeAt(100)},
		{ChatID: "1001@chatroom", LocalID: 7, Sender: "wxid_test_aunt", Kind: "image", Text: "[图片]", SentAt: changeAt(50)},
		{ChatID: "wxid_test_mom", LocalID: 2, Sender: "wxid_test_me", Kind: "text", Text: "早", SentAt: changeAt(40)},
		{ChatID: "wxid_test_mom", LocalID: 3, Sender: "wxid_test_mom", Kind: "voice", Text: "[语音]", SentAt: changeAt(300)},
	})
	if err != nil || n != 4 {
		t.Fatalf("InsertMessages = %d, %v; want 4", n, err)
	}
	want := fmt.Sprint([][]Change{{
		{ChatID: "1001@chatroom", MinAt: changeAt(50).Unix(), MaxAt: changeAt(50).Unix()},
		{ChatID: "wxid_test_mom", MinAt: changeAt(40).Unix(), MaxAt: changeAt(300).Unix()},
	}})
	if got := fmt.Sprint(*calls); got != want {
		t.Fatalf("hook calls = %s, want %s (one call, one Change per chat, sorted by chat)", got, want)
	}
}

func TestInsertMessagesReportsSenderAndKindRewrites(t *testing.T) {
	s := testStore(t)
	if _, err := s.InsertMessages([]Message{
		{ChatID: "wxid_test_mom", LocalID: 1, Sender: "wxid_test_mom", Kind: "text", Text: "早", SentAt: changeAt(100)},
		{ChatID: "wxid_test_mom", LocalID: 2, Sender: "wxid_test_mom", Kind: "text", Text: "在吗", SentAt: changeAt(200)},
		{ChatID: "wxid_test_mom", LocalID: 3, Sender: "wxid_test_mom", Kind: "other", Text: "[消息]", SentAt: changeAt(300)},
	}); err != nil {
		t.Fatal(err)
	}
	calls := changeCalls(s)
	// A history re-read: row 1's sender and row 3's kind are parsed anew. The
	// re-read carries other times; the rows keep their stored sent_at.
	n, err := s.InsertMessages([]Message{
		{ChatID: "wxid_test_mom", LocalID: 1, Sender: "wxid_test_me", Kind: "text", Text: "早", SentAt: changeAt(999)},
		{ChatID: "wxid_test_mom", LocalID: 2, Sender: "wxid_test_mom", Kind: "text", Text: "在吗", SentAt: changeAt(200)},
		{ChatID: "wxid_test_mom", LocalID: 3, Sender: "wxid_test_mom", Kind: "app", Text: "[文件] 测试.xlsx", SentAt: changeAt(5)},
	})
	if err != nil || n != 0 {
		t.Fatalf("InsertMessages = %d, %v; want 0 new rows", n, err)
	}
	want := fmt.Sprint([][]Change{{{ChatID: "wxid_test_mom", MinAt: changeAt(100).Unix(), MaxAt: changeAt(300).Unix()}}})
	if got := fmt.Sprint(*calls); got != want {
		t.Fatalf("hook calls = %s, want %s (rows 1 and 3, at their stored times)", got, want)
	}
	got, err := s.Messages("wxid_test_mom", time.Time{}, time.Time{}, 10, 0)
	if err != nil || len(got) != 3 {
		t.Fatalf("Messages = %+v, %v", got, err)
	}
	if got[0].Sender != "wxid_test_me" || got[0].SentAt.Unix() != changeAt(100).Unix() ||
		got[2].Kind != "app" || got[2].Text != "[文件] 测试.xlsx" || got[2].SentAt.Unix() != changeAt(300).Unix() {
		t.Fatalf("rewritten rows = %+v", got)
	}
}

func TestInsertMessagesDoesNotReportTextOnlyOrUnchangedRows(t *testing.T) {
	s := testStore(t)
	row := Message{ChatID: "wxid_test_mom", LocalID: 1, Sender: "wxid_test_mom", Kind: "other", Text: "[消息]",
		RawType: 49, SentAt: changeAt(100)} // no server id yet: one may be filled in
	if _, err := s.InsertMessages([]Message{row}); err != nil {
		t.Fatal(err)
	}
	calls := changeCalls(s)
	if _, err := s.InsertMessages([]Message{row}); err != nil {
		t.Fatal(err)
	}
	edited := row
	edited.Text, edited.RawType, edited.ServerID = "[消息] 季度报表", 50, "new-server"
	if _, err := s.InsertMessages([]Message{edited}); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 0 {
		t.Fatalf("hook calls = %v; want none for an unchanged row and a text-only change", *calls)
	}
	got, err := s.Messages("wxid_test_mom", time.Time{}, time.Time{}, 10, 0)
	if err != nil || len(got) != 1 || got[0].Text != "[消息] 季度报表" || got[0].RawType != 50 || got[0].ServerID != "new-server" {
		t.Fatalf("text-only change not stored: %+v, %v", got, err)
	}
	hits, err := s.Search("季度报表", "", time.Time{}, time.Time{}, 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("the full-text index missed the new text: %+v, %v", hits, err)
	}
}

func TestInsertMessagesCallsTheHookOncePerCommit(t *testing.T) {
	s := testStore(t)
	calls := changeCalls(s)
	for i := int64(1); i <= 2; i++ {
		if _, err := s.InsertMessages([]Message{
			{ChatID: "wxid_test_mom", LocalID: 2*i - 1, Kind: "text", Text: "x", SentAt: changeAt(10 * i)},
			{ChatID: "wxid_test_mom", LocalID: 2 * i, Kind: "text", Text: "x", SentAt: changeAt(10*i + 1)},
		}); err != nil {
			t.Fatal(err)
		}
	}
	if len(*calls) != 2 {
		t.Fatalf("hook calls = %v; want one per InsertMessages", *calls)
	}

	// A failed transaction calls nothing.
	if _, err := s.db.Exec(`DROP TABLE media_hints`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertMessages([]Message{{ChatID: "wxid_test_mom", LocalID: 9, Kind: "file", Text: "x", SentAt: changeAt(90),
		MediaHint: &MediaHint{Kind: "file", FileName: "a.pdf"}}}); err == nil {
		t.Fatal("want the media hint write to fail")
	}
	if len(*calls) != 2 {
		t.Fatalf("hook calls after a rolled-back insert = %v; want still 2", *calls)
	}

	s.SetOnChanged(nil)
	if _, err := s.InsertMessages([]Message{{ChatID: "wxid_test_mom", LocalID: 10, Kind: "text", Text: "x", SentAt: changeAt(100)}}); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 2 {
		t.Fatalf("hook calls after SetOnChanged(nil) = %v; want still 2", *calls)
	}
}
