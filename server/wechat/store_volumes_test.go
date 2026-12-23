package wechat

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// volumesMacNewYork runs the test with the Mac on New York time and returns
// the home zone, Asia/Shanghai, so a day or month taken in time.Local shows.
func volumesMacNewYork(t *testing.T) *time.Location {
	t.Helper()
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	sh, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	saved := time.Local
	time.Local = ny
	t.Cleanup(func() { time.Local = saved })
	return sh
}

// volumesStore holds four chats around September 2026 (times in sh):
//   - wxid_test_mom, no chats row, contact remark 测试妈妈: the last second of
//     August, 1 Sep 00:00:00 and 13:00 (one home day, two New York days),
//     30 Sep 23:59:59 from me (wxid_test_me), 1 Oct 00:00:00;
//   - 1001@chatroom, no chats or contacts row: four messages on 2 Sep, two of them mine;
//   - 2002@chatroom, chats row 测试家族群: three messages on 3 and 4 Sep;
//   - wxid_test_nick, a contact with only a nickname (测试昵称): one on 5 Sep.
func volumesStore(t *testing.T, sh *time.Location) *Store {
	t.Helper()
	s := testStore(t)
	if err := s.UpsertContacts([]Contact{{WxID: "wxid_test_mom", Remark: "测试妈妈", Nick: "秀兰"}, {WxID: "wxid_test_nick", Nick: "测试昵称"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertChats([]Chat{{ID: "2002@chatroom", DisplayName: "测试家族群", LastAt: time.Date(2026, 9, 4, 9, 30, 0, 0, sh)}}); err != nil {
		t.Fatal(err)
	}
	at := func(m time.Month, d, hh, mm, ss int) time.Time { return time.Date(2026, m, d, hh, mm, ss, 0, sh) }
	msg := func(chat string, id int64, sender string, when time.Time) Message {
		return Message{ChatID: chat, LocalID: id, Sender: sender, Kind: "text", Text: "测试", SentAt: when}
	}
	if _, err := s.InsertMessages([]Message{
		msg("wxid_test_mom", 1, "wxid_test_mom", at(8, 31, 23, 59, 59)),
		msg("wxid_test_mom", 2, "wxid_test_mom", at(9, 1, 0, 0, 0)),
		msg("wxid_test_mom", 3, "wxid_test_mom", at(9, 1, 13, 0, 0)),
		msg("wxid_test_mom", 4, "wxid_test_me", at(9, 30, 23, 59, 59)),
		msg("wxid_test_mom", 5, "wxid_test_mom", at(10, 1, 0, 0, 0)),
		msg("1001@chatroom", 1, "wxid_test_c1", at(9, 2, 10, 0, 0)),
		msg("1001@chatroom", 2, "wxid_test_me", at(9, 2, 10, 1, 0)),
		msg("1001@chatroom", 3, "wxid_test_me", at(9, 2, 10, 2, 0)),
		msg("1001@chatroom", 4, "wxid_test_c2", at(9, 2, 10, 3, 0)),
		msg("2002@chatroom", 1, "wxid_test_c1", at(9, 3, 9, 0, 0)),
		msg("2002@chatroom", 2, "wxid_test_c2", at(9, 4, 9, 0, 0)),
		msg("2002@chatroom", 3, "wxid_test_c1", at(9, 4, 9, 30, 0)),
		msg("wxid_test_nick", 1, "wxid_test_nick", at(9, 5, 12, 0, 0)),
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

// volumeRows is one "chat|name|total|mine|days|last" line per volume.
func volumeRows(vols []ChatVolume, loc *time.Location) string {
	var b strings.Builder
	for _, v := range vols {
		fmt.Fprintf(&b, "%s|%s|%d|%d|%d|%s\n", v.ChatID, v.Name, v.Total, v.Mine, v.Days, v.LastAt.In(loc).Format("2006-01-02 15:04:05"))
	}
	return b.String()
}

// ChatVolumes counts each chat's messages in an inclusive range, chats
// without a chats row too; names fall back from the chat to the contact's
// remark, its nickname, the id; days are home-zone days; most messages
// first, then chat id.
func TestChatVolumes(t *testing.T) {
	sh := volumesMacNewYork(t)
	s := volumesStore(t, sh)
	from := time.Date(2026, 9, 1, 0, 0, 0, 0, sh)
	to := time.Date(2026, 9, 30, 23, 59, 59, 0, sh)

	got, err := s.ChatVolumes(from, to, "wxid_test_me", sh)
	if err != nil {
		t.Fatal(err)
	}
	want := "1001@chatroom|1001@chatroom|4|2|1|2026-09-02 10:03:00\n" +
		"2002@chatroom|测试家族群|3|0|2|2026-09-04 09:30:00\n" +
		"wxid_test_mom|测试妈妈|3|1|2|2026-09-30 23:59:59\n" +
		"wxid_test_nick|测试昵称|1|0|1|2026-09-05 12:00:00\n"
	if rows := volumeRows(got, sh); rows != want {
		t.Errorf("ChatVolumes(September) =\n%swant\n%s", rows, want)
	}

	unknown, err := s.ChatVolumes(from, to, "", sh)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range unknown {
		if v.Mine != 0 {
			t.Errorf("without the self wxid, %s counts %d messages as mine", v.ChatID, v.Mine)
		}
	}

	all, err := s.ChatVolumes(time.Time{}, time.Time{}, "wxid_test_me", sh)
	if err != nil {
		t.Fatal(err)
	}
	wantAll := "wxid_test_mom|测试妈妈|5|1|4|2026-10-01 00:00:00\n" +
		"1001@chatroom|1001@chatroom|4|2|1|2026-09-02 10:03:00\n" +
		"2002@chatroom|测试家族群|3|0|2|2026-09-04 09:30:00\n" +
		"wxid_test_nick|测试昵称|1|0|1|2026-09-05 12:00:00\n"
	if rows := volumeRows(all, sh); rows != wantAll {
		t.Errorf("ChatVolumes(all time) =\n%swant\n%s", rows, wantAll)
	}

	none, err := s.ChatVolumes(time.Date(2027, 1, 1, 0, 0, 0, 0, sh), time.Time{}, "wxid_test_me", sh)
	if err != nil || len(none) != 0 {
		t.Errorf("ChatVolumes(2027 on) = %+v, %v; want none", none, err)
	}
}

// HasChatMessages and HasSender match an id exactly, never a part of it,
// and the chat lookup goes through the messages primary key.
func TestHasChatMessagesAndHasSender(t *testing.T) {
	s := volumesStore(t, time.UTC)
	for _, tc := range []struct {
		id   string
		want bool
	}{{"1001@chatroom", true}, {"wxid_test_mom", true}, {"1001", false}, {"", false}} {
		if got, err := s.HasChatMessages(tc.id); err != nil || got != tc.want {
			t.Errorf("HasChatMessages(%q) = %v, %v; want %v", tc.id, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		wxid string
		want bool
	}{{"wxid_test_me", true}, {"wxid_test_c2", true}, {"wxid_test", false}, {"", false}} {
		if got, err := s.HasSender(tc.wxid); err != nil || got != tc.want {
			t.Errorf("HasSender(%q) = %v, %v; want %v", tc.wxid, got, err, tc.want)
		}
	}

	rows, err := s.db.Query(`EXPLAIN QUERY PLAN `+hasChatMessagesSQL, "1001@chatroom")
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
	if len(plan) != 1 || !strings.HasPrefix(plan[0], "SEARCH messages USING") {
		t.Errorf("HasChatMessages plan = %q, want one index search of messages", plan)
	}
}
