package wechat

import (
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// searchDay is 09:00 UTC on the given April 2025 day.
func searchDay(d int) time.Time { return time.Date(2025, 4, d, 9, 0, 0, 0, time.UTC) }

// seedSearch stores three text messages and two pictures holding 京都 in
// two chats, on different days, and one message without it.
func seedSearch(t *testing.T) *Store {
	t.Helper()
	s := testStore(t)
	if err := s.UpsertChats([]Chat{{ID: "wxid_test_wife", DisplayName: "测试老婆"}, {ID: "1001@chatroom", DisplayName: "测试项目群"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertMessages([]Message{
		{ChatID: "wxid_test_wife", LocalID: 1, Sender: "wxid_test_wife", Kind: "text", Text: "明天去京都站", SentAt: searchDay(3)},
		{ChatID: "1001@chatroom", LocalID: 5, Sender: "wxid_test_zhang", Kind: "text", Text: "京都的样品寄出了", SentAt: searchDay(1)},
		{ChatID: "wxid_test_wife", LocalID: 2, Sender: "wxid_test_wife", Kind: "text", Text: "京都好玩", SentAt: searchDay(5)},
		{ChatID: "wxid_test_wife", LocalID: 3, Sender: "wxid_test_wife", Kind: "text", Text: "晚饭吃什么", SentAt: searchDay(4)},
	}); err != nil {
		t.Fatal(err)
	}
	addImage(t, s, "", "wxid_test_wife", 10, searchDay(2), "sha_ticket", "t/t.jpg", "original", "2025-04")
	addImage(t, s, "", "1001@chatroom", 11, searchDay(6), "sha_list", "l/l.jpg", "original", "2025-04")
	if err := s.SaveOCR("sha_ticket", "京都駅 八条口", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveOCR("sha_list", "京都 样品清单", nil); err != nil {
		t.Fatal(err)
	}
	return s
}

// localIDs lists the messages' local ids in order.
func localIDs(msgs []Message) []int64 {
	out := []int64{}
	for _, m := range msgs {
		out = append(out, m.LocalID)
	}
	return out
}

func TestSearchWithOldestFirst(t *testing.T) {
	s := seedSearch(t)
	for _, c := range []struct {
		name string
		o    SearchOptions
		want []int64
	}{
		{"newest first by default", SearchOptions{Keyword: "京都"}, []int64{2, 1, 5}},
		{"oldest first", SearchOptions{Keyword: "京都", OldestFirst: true}, []int64{5, 1, 2}},
		{"the oldest two", SearchOptions{Keyword: "京都", OldestFirst: true, Limit: 2}, []int64{5, 1}},
		{"three runes use the trigram index", SearchOptions{Keyword: "去京都站", OldestFirst: true}, []int64{1}},
		{"inclusive range", SearchOptions{Keyword: "京都", OldestFirst: true, From: searchDay(3), To: searchDay(5)}, []int64{1, 2}},
		{"one chat", SearchOptions{Keyword: "京都", Chat: "测试老婆", OldestFirst: true}, []int64{1, 2}},
	} {
		msgs, err := s.SearchWith(c.o)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := localIDs(msgs); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSearchMediaTextWithOldestFirst(t *testing.T) {
	s := seedSearch(t)
	for _, c := range []struct {
		name string
		o    SearchOptions
		want []int64
	}{
		{"newest first by default", SearchOptions{Keyword: "京都"}, []int64{11, 10}},
		{"oldest first", SearchOptions{Keyword: "京都", OldestFirst: true}, []int64{10, 11}},
		{"the oldest one", SearchOptions{Keyword: "京都", OldestFirst: true, Limit: 1}, []int64{10}},
		{"three runes use the trigram index", SearchOptions{Keyword: "样品清单", OldestFirst: true}, []int64{11}},
		{"one chat", SearchOptions{Keyword: "京都", Chat: "测试项目群", OldestFirst: true}, []int64{11}},
	} {
		msgs, err := s.SearchMediaTextWith(c.o)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := localIDs(msgs); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// Search and SearchMediaText keep their signatures and stay newest first.
func TestSearchWrappersStayNewestFirst(t *testing.T) {
	s := seedSearch(t)
	msgs, err := s.Search("京都", "", time.Time{}, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := localIDs(msgs); !reflect.DeepEqual(got, []int64{2, 1, 5}) {
		t.Errorf("Search = %v, want [2 1 5]", got)
	}
	msgs, err = s.SearchMediaText("京都", "", time.Time{}, time.Time{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := localIDs(msgs); !reflect.DeepEqual(got, []int64{11}) {
		t.Errorf("SearchMediaText = %v, want [11]", got)
	}
}

// addScopedText stores one text message.
func addScopedText(t *testing.T, s *Store, chatID string, localID int64, sender string, at time.Time, text string) {
	t.Helper()
	if _, err := s.InsertMessages([]Message{{ChatID: chatID, LocalID: localID, Sender: sender, Kind: "text", Text: text, SentAt: at}}); err != nil {
		t.Fatal(err)
	}
}

// addScopedPicture stores one picture message whose image reads text.
func addScopedPicture(t *testing.T, s *Store, chatID string, localID int64, sender string, at time.Time, sha, text string) {
	t.Helper()
	if _, err := s.InsertMessages([]Message{{ChatID: chatID, LocalID: localID, Sender: sender, Kind: "image", Text: "[图片]", SentAt: at}}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMediaAsset(MediaAsset{SHA256: sha, RelPath: sha + ".jpg", MIME: "image/jpeg", Kind: "image", Size: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkMessageMedia(chatID, localID, sha, "file_key"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveOCR(sha, text, nil); err != nil {
		t.Fatal(err)
	}
}

// scopedHits is "chat#local" per message, sorted, joined by ",".
func scopedHits(msgs []Message) string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.ChatID+"#"+strconv.FormatInt(m.LocalID, 10))
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

// A chat is matched by its exact id, also without a chats row (41 such
// chats hold 7% of the real messages), or by a part of its display name; a
// part of an id matches nothing. Text and picture hits alike.
func TestSearchWithFindsAChatWithoutAChatsRow(t *testing.T) {
	s := testStore(t)
	at := time.Date(2026, 9, 3, 2, 0, 0, 0, time.UTC)
	if err := s.UpsertChats([]Chat{{ID: "2002@chatroom", DisplayName: "测试家族群", LastAt: at}}); err != nil {
		t.Fatal(err)
	}
	addScopedText(t, s, "1001@chatroom", 1, "wxid_test_c1", at, "测试报价 群一")
	addScopedPicture(t, s, "1001@chatroom", 2, "wxid_test_c1", at.Add(time.Minute), "sha-1001", "测试报价单")
	addScopedText(t, s, "2002@chatroom", 1, "wxid_test_c1", at, "测试报价 家族")
	addScopedPicture(t, s, "2002@chatroom", 2, "wxid_test_c1", at.Add(time.Minute), "sha-2002", "测试报价单")
	for _, tc := range []struct {
		chat, text, pictures string
	}{
		{"1001@chatroom", "1001@chatroom#1", "1001@chatroom#2"},
		{"2002@chatroom", "2002@chatroom#1", "2002@chatroom#2"},
		{"家族", "2002@chatroom#1", "2002@chatroom#2"},
		{"1001", "", ""},
		{"", "1001@chatroom#1,2002@chatroom#1", "1001@chatroom#2,2002@chatroom#2"},
	} {
		o := SearchOptions{Keyword: "测试报价", Chat: tc.chat}
		text, err := s.SearchWith(o)
		if err != nil {
			t.Fatal(err)
		}
		pictures, err := s.SearchMediaTextWith(o)
		if err != nil {
			t.Fatal(err)
		}
		if got := scopedHits(text); got != tc.text {
			t.Errorf("SearchWith chat %q = %q, want %q", tc.chat, got, tc.text)
		}
		if got := scopedHits(pictures); got != tc.pictures {
			t.Errorf("SearchMediaTextWith chat %q = %q, want %q", tc.chat, got, tc.pictures)
		}
	}
}

// Senders keeps only those senders' messages, text and picture hits alike;
// at most maxSearchSenders of them are used.
func TestSearchWithKeepsOnlyTheSenders(t *testing.T) {
	s := testStore(t)
	at := time.Date(2026, 9, 3, 2, 0, 0, 0, time.UTC)
	addScopedText(t, s, "1001@chatroom", 1, "wxid_test_c1", at, "测试报价 甲")
	addScopedText(t, s, "1001@chatroom", 2, "wxid_test_c2", at.Add(time.Minute), "测试报价 乙")
	addScopedText(t, s, "1001@chatroom", 3, "wxid_test_c3", at.Add(2*time.Minute), "测试报价 丙")
	addScopedPicture(t, s, "1001@chatroom", 4, "wxid_test_c1", at.Add(3*time.Minute), "pic-4", "测试报价单")
	addScopedPicture(t, s, "1001@chatroom", 5, "wxid_test_c2", at.Add(4*time.Minute), "pic-5", "测试报价单")
	padded := func(n int, last string) []string {
		out := make([]string, 0, n)
		for i := 1; i < n; i++ {
			out = append(out, "wxid_test_pad"+strconv.Itoa(i))
		}
		return append(out, last)
	}
	for _, tc := range []struct {
		name           string
		senders        []string
		text, pictures string
	}{
		{"any", nil, "1001@chatroom#1,1001@chatroom#2,1001@chatroom#3", "1001@chatroom#4,1001@chatroom#5"},
		{"one", []string{"wxid_test_c1"}, "1001@chatroom#1", "1001@chatroom#4"},
		{"two", []string{"wxid_test_c1", "wxid_test_c3"}, "1001@chatroom#1,1001@chatroom#3", "1001@chatroom#4"},
		{"nobody", []string{"wxid_test_nobody"}, "", ""},
		{"20th", padded(maxSearchSenders, "wxid_test_c2"), "1001@chatroom#2", "1001@chatroom#5"},
		{"21st", padded(maxSearchSenders+1, "wxid_test_c2"), "", ""},
	} {
		o := SearchOptions{Keyword: "测试报价", Senders: tc.senders}
		text, err := s.SearchWith(o)
		if err != nil {
			t.Fatal(err)
		}
		pictures, err := s.SearchMediaTextWith(o)
		if err != nil {
			t.Fatal(err)
		}
		if got := scopedHits(text); got != tc.text {
			t.Errorf("%s: SearchWith = %q, want %q", tc.name, got, tc.text)
		}
		if got := scopedHits(pictures); got != tc.pictures {
			t.Errorf("%s: SearchMediaTextWith = %q, want %q", tc.name, got, tc.pictures)
		}
	}
}
