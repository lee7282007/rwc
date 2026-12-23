package wechat

import (
	"reflect"
	"testing"
	"time"
)

// yearlyZones pins the Mac to New York time, so a count taken in time.Local
// shows, and returns the home zone, Asia/Shanghai.
func yearlyZones(t *testing.T) *time.Location {
	t.Helper()
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	saved := time.Local
	time.Local = ny
	t.Cleanup(func() { time.Local = saved })
	home, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	return home
}

// yearlyMsg is one synthetic text message.
func yearlyMsg(chat string, id int64, sender string, at time.Time) Message {
	return Message{ChatID: chat, LocalID: id, Sender: sender, Kind: "text", Text: "测试消息", SentAt: at}
}

func TestChatYearlyCountsOneChatInTheHomeZone(t *testing.T) {
	home := yearlyZones(t)
	s := testStore(t)
	const mom, self = "wxid_test_mom", "wxid_test_self"
	utc := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, time.UTC) }
	if _, err := s.InsertMessages([]Message{
		yearlyMsg(mom, 1, self, utc(2019, 6, 1, 2, 0)),
		yearlyMsg(mom, 2, mom, utc(2019, 12, 31, 16, 30)), // 2020-01-01 00:30 in Shanghai, still 2019 in New York
		yearlyMsg(mom, 3, mom, utc(2020, 2, 3, 1, 0)),
		yearlyMsg(mom, 4, self, utc(2020, 2, 3, 1, 5)),
		yearlyMsg(mom, 5, mom, utc(2020, 2, 29, 15, 0)),
		yearlyMsg(mom, 6, self, utc(2026, 10, 8, 13, 14)), // 2026-10-08 21:14 in Shanghai
		yearlyMsg("wxid_test_dad", 1, self, utc(2026, 10, 9, 1, 0)),
		yearlyMsg("1001@chatroom", 1, mom, utc(2026, 10, 9, 2, 0)),
	}); err != nil {
		t.Fatal(err)
	}
	want := ChatYears{Total: 6, Mine: 3,
		Years:  []YearCount{{Year: 2019, Count: 1}, {Year: 2020, Count: 4}, {Year: 2026, Count: 1}},
		LastAt: utc(2026, 10, 8, 13, 14), TopMonth: "2020-02", TopMonthCount: 3}
	got, err := s.ChatYearly(mom, home, self)
	if err != nil {
		t.Fatal(err)
	}
	if !got.LastAt.Equal(want.LastAt) || got.LastAt.Location() != home {
		t.Fatalf("LastAt = %v, want %v in the home zone", got.LastAt, want.LastAt)
	}
	got.LastAt = want.LastAt
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ChatYearly = %+v\nwant %+v", got, want)
	}

	// Without the self wxid nothing counts as mine.
	if got, err := s.ChatYearly(mom, home, ""); err != nil || got.Total != 6 || got.Mine != 0 {
		t.Fatalf("self unknown = %+v, %v; want 6 messages, Mine 0", got, err)
	}
	// A chat without messages, and a prefix of a chat id, which is another chat.
	for _, id := range []string{"wxid_test_nobody", "wxid_test_mo"} {
		if got, err := s.ChatYearly(id, home, self); err != nil || !reflect.DeepEqual(got, ChatYears{}) {
			t.Fatalf("ChatYearly(%s) = %+v, %v; want the zero value", id, got, err)
		}
	}

	// Two months with as many messages each: the earlier one is the top month.
	if _, err := s.InsertMessages([]Message{
		yearlyMsg("wxid_test_aunt", 1, self, utc(2024, 5, 1, 4, 0)),
		yearlyMsg("wxid_test_aunt", 2, self, utc(2024, 3, 1, 4, 0)),
		yearlyMsg("wxid_test_aunt", 3, self, utc(2024, 5, 2, 4, 0)),
		yearlyMsg("wxid_test_aunt", 4, self, utc(2024, 3, 2, 4, 0)),
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ChatYearly("wxid_test_aunt", home, self); err != nil || got.TopMonth != "2024-03" || got.TopMonthCount != 2 {
		t.Fatalf("a tie = %+v, %v; want 2024-03 with 2", got, err)
	}
}

func TestExactPersonContactsMatchesAWholeRemarkOrNick(t *testing.T) {
	s := testStore(t)
	if err := s.UpsertContacts([]Contact{
		{WxID: "wxid_test_aunt2", Nick: "王阿姨"},
		{WxID: "wxid_test_aunt1", Remark: "王阿姨", Nick: "阿姨"},
		{WxID: "wxid_test_cousin", Remark: "王阿姨表妹"},
		{WxID: "wxid_test_case", Nick: "Wang"},
		{WxID: "wxid_test_blank", Nick: "没有备注"},
		{WxID: "1001@chatroom", Nick: "王阿姨", IsGroup: true},
		{WxID: "gh_test_shop", Nick: "王阿姨"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		want []string
	}{
		{" 王阿姨 ", []string{"wxid_test_aunt1", "wxid_test_aunt2"}}, // remark or nick, trimmed, by wxid; no group, no official account
		{"阿姨", []string{"wxid_test_aunt1"}},                       // a nick; 王阿姨 only contains it
		{"表妹", []string{}},                                        // contained in a remark is not exact
		{"wang", []string{}},                                      // case counts
		{"wxid_test_aunt1", []string{}},                           // a wxid is neither a remark nor a nick
		{"", []string{}},                                          // "" never matches a contact without a remark
	} {
		got, err := s.ExactPersonContacts(c.name)
		if err != nil || !reflect.DeepEqual(pickerIDs(got), c.want) {
			t.Errorf("ExactPersonContacts(%q) = %v, %v; want %v", c.name, pickerIDs(got), err, c.want)
		}
	}
	got, err := s.ExactPersonContacts("阿姨")
	if err != nil || len(got) != 1 || got[0] != (Contact{WxID: "wxid_test_aunt1", Remark: "王阿姨", Nick: "阿姨"}) {
		t.Fatalf("ExactPersonContacts(阿姨) = %+v, %v; want the contact with its remark and nick", got, err)
	}
}
