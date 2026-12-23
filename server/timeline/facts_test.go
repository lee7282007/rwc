package timeline

import (
	"database/sql"
	"reflect"
	"testing"
)

// factsService is a Service over a fresh index; rows, when given, are
// written straight through the writer in one transaction (each a statement
// and its arguments).
func factsService(t *testing.T, rows ...[]any) *Service {
	t.Helper()
	idx, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	if len(rows) > 0 {
		if err := idx.tx(func(tx *sql.Tx) error {
			for _, r := range rows {
				if _, err := tx.Exec(r[0].(string), r[1:]...); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	return NewService(Config{Index: idx, Owner: "3f2b8c1e-7a4d-4e21-9b6f-0c5d8e7a1b23"})
}

const (
	factsPhotoWechat = `INSERT INTO photo_wechat (photo_id, chat_id, local_id, sent_at) VALUES (?, ?, ?, ?)`
	factsPhotoChat   = `INSERT INTO photo_chat_media (photo_id, chat_id) VALUES (?, ?)`
	factsChatDay     = `INSERT INTO chat_days (chat_id, day, kind, total, mine, first_at, last_at, segments, big_segments)
		VALUES (?, ?, ?, ?, ?, 0, 0, 1, 0)`
)

func TestPhotoChatsJoinsMessageAndChatLevelCopies(t *testing.T) {
	s := factsService(t,
		[]any{factsPhotoWechat, "p1", "wxid_test_mom", 10, 1000},
		[]any{factsPhotoWechat, "p1", "wxid_test_mom", 11, 1001}, // sent twice in one chat: the chat once
		[]any{factsPhotoWechat, "p1", "1001@chatroom", 5, 1002},
		[]any{factsPhotoWechat, "p2", "wxid_test_pal", 3, 900},
		[]any{factsPhotoChat, "p1", "wxid_test_mom"},  // also known at chat level: still once
		[]any{factsPhotoChat, "p3", "wxid_test_aunt"}, // known only by its chat
	)
	got, err := s.PhotoChats()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"p1": {"1001@chatroom", "wxid_test_mom"},
		"p2": {"wxid_test_pal"},
		"p3": {"wxid_test_aunt"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PhotoChats = %v, want %v", got, want)
	}
}

func TestPrivateChatDaysAndTotalsCountPrivateChatsOnly(t *testing.T) {
	s := factsService(t,
		[]any{factsChatDay, "wxid_test_mom", "2026-09-12", "private", 26, 11},
		[]any{factsChatDay, "wxid_test_mom", "2026-09-10", "private", 4, 1},
		[]any{factsChatDay, "wxid_test_pal", "2026-01-01", "private", 2, nil}, // self wxid unknown then
		[]any{factsChatDay, "filehelper", "2026-09-12", "self", 3, 3},
		[]any{factsChatDay, "1001@chatroom", "2026-09-12", "group", 40, 5},
	)
	days, err := s.PrivateChatDays()
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string][]string{"wxid_test_mom": {"2026-09-10", "2026-09-12"}, "wxid_test_pal": {"2026-01-01"}}; !reflect.DeepEqual(days, want) {
		t.Fatalf("PrivateChatDays = %v, want %v", days, want)
	}
	totals, err := s.PrivateChatTotals()
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{"wxid_test_mom": 30, "wxid_test_pal": 2}; !reflect.DeepEqual(totals, want) {
		t.Fatalf("PrivateChatTotals = %v, want %v", totals, want)
	}
}

func TestFactsOfAnEmptyIndexAreEmpty(t *testing.T) {
	s := factsService(t)
	chats, err1 := s.PhotoChats()
	days, err2 := s.PrivateChatDays()
	totals, err3 := s.PrivateChatTotals()
	if err1 != nil || err2 != nil || err3 != nil {
		t.Fatal(err1, err2, err3)
	}
	if chats == nil || days == nil || totals == nil || len(chats)+len(days)+len(totals) != 0 {
		t.Fatalf("facts = %v, %v, %v; want three empty maps", chats, days, totals)
	}
}
