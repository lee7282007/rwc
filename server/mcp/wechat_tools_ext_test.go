package mcp

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// extSelf is the WeChat account folder name; its own messages carry the
// sender wxid_test_me.
const extSelf = "wxid_test_me_1f2e"

// extStore holds, in the home zone sh:
//   - 测试妈妈 (wxid_test_mom, nick 秀兰, a chats row): #1 1 Sep 08:00 and
//     #2 13:00 (one home day, two New York days), #3 mine on 2 Sep 23:30,
//     #4 a picture on 10 Sep 12:00 that reads 测试发票, #5 1 Oct 09:00;
//   - 1001@chatroom, a group with messages but no chats or contacts row:
//     #1 测试同事甲, #2 me, #3 wxid_test_c3 (no contacts row) on 3 Sep, #4
//     测试同事乙 on 4 Sep, #5 a picture from 测试同事甲 on 10 Sep 10:05 that
//     reads 测试发票;
//   - 2002@chatroom, a group known only as a contact (nick 测试妈妈群): #1
//     测试同事甲 on 20 Aug;
//   - contacts 测试同事甲 (wxid_test_c1) and 测试同事乙 (wxid_test_c2).
//
// Text messages read "测试报价 …". With self, wechat.db knows the self wxid.
func extStore(t *testing.T, sh *time.Location, self bool) *wechat.Store {
	t.Helper()
	s, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.UpsertContacts([]wechat.Contact{
		{WxID: "wxid_test_mom", Remark: "测试妈妈", Nick: "秀兰"},
		{WxID: "wxid_test_c1", Remark: "测试同事甲"},
		{WxID: "wxid_test_c2", Remark: "测试同事乙"},
		{WxID: "2002@chatroom", Nick: "测试妈妈群", IsGroup: true},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertChats([]wechat.Chat{{ID: "wxid_test_mom", DisplayName: "测试妈妈", LastAt: time.Date(2026, 10, 1, 9, 0, 0, 0, sh)}}); err != nil {
		t.Fatal(err)
	}
	at := func(m time.Month, d, hh, mm int) time.Time { return time.Date(2026, m, d, hh, mm, 0, 0, sh) }
	text := func(chat string, id int64, sender string, when time.Time, body string) wechat.Message {
		return wechat.Message{ChatID: chat, LocalID: id, Sender: sender, Kind: "text", Text: "测试报价 " + body, SentAt: when}
	}
	picture := func(chat string, id int64, sender string, when time.Time) wechat.Message {
		return wechat.Message{ChatID: chat, LocalID: id, Sender: sender, Kind: "image", Text: "[图片]", SentAt: when}
	}
	addMessages(t, s,
		text("wxid_test_mom", 1, "wxid_test_mom", at(9, 1, 8, 0), "一"),
		text("wxid_test_mom", 2, "wxid_test_mom", at(9, 1, 13, 0), "二"),
		text("wxid_test_mom", 3, "wxid_test_me", at(9, 2, 23, 30), "三"),
		picture("wxid_test_mom", 4, "wxid_test_mom", at(9, 10, 12, 0)),
		text("wxid_test_mom", 5, "wxid_test_mom", at(10, 1, 9, 0), "十月"),
		text("1001@chatroom", 1, "wxid_test_c1", at(9, 3, 10, 0), "群一"),
		text("1001@chatroom", 2, "wxid_test_me", at(9, 3, 10, 1), "群二"),
		text("1001@chatroom", 3, "wxid_test_c3", at(9, 3, 10, 2), "群三"),
		text("1001@chatroom", 4, "wxid_test_c2", at(9, 4, 10, 0), "群四"),
		picture("1001@chatroom", 5, "wxid_test_c1", at(9, 10, 10, 5)),
		text("2002@chatroom", 1, "wxid_test_c1", at(8, 20, 10, 0), "八月"),
	)
	for _, p := range []struct {
		chat string
		id   int64
		sha  string
	}{{"wxid_test_mom", 4, "pic-mom-4"}, {"1001@chatroom", 5, "pic-1001-5"}} {
		linkFile(t, s, p.chat, p.id, p.sha, p.sha+".jpg", "image", "original", "2026-09")
		if err := s.SaveOCR(p.sha, "测试发票", nil); err != nil {
			t.Fatal(err)
		}
	}
	if self {
		if err := s.SetSelf(extSelf); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// extHandler serves the WeChat tools over s (media copies under a fresh
// folder) in the home zone sh, with an optional people service and
// timeline (nil for none).
func extHandler(t *testing.T, s *wechat.Store, sh *time.Location, people People, tl Timeline) http.Handler {
	t.Helper()
	return NewHandler(Deps{Wechat: s, WechatMediaRoot: t.TempDir(), WechatSelf: extSelf, Secret: testSecret,
		Home: func() *time.Location { return sh }, Media: Media{People: people, Timeline: tl}})
}

// Without from, to or sort=messages list_chats answers exactly as before.
func TestListChatsWithoutTheNewArgumentsIsUnchanged(t *testing.T) {
	macZoneNewYork(t)
	h := NewHandler(Deps{Wechat: newTestStore(t), Secret: testSecret, Home: homeShanghai(t)})
	want := "时间按 Asia/Shanghai（常用时区）显示\n老王（wxid_friend）最后活跃 2023-11-15 06:16\n"
	for _, args := range []map[string]any{{}, {"sort": "recent"}, {"query": "老王", "limit": 5}} {
		if text, isErr := callText(t, h, "list_chats", args, permission); isErr || text != want {
			t.Errorf("list_chats %v = %q (isError %v), want %q", args, text, isErr, want)
		}
	}
	if text, _ := callText(t, h, "list_chats", map[string]any{"query": "无此会话"}, permission); text != "时间按 Asia/Shanghai（常用时区）显示\n没有匹配的会话。" {
		t.Errorf("list_chats with no match = %q", text)
	}
}

// With a range or sort=messages each line counts the range's messages,
// chats without a chats row included (by id); days are home-zone days; the
// order is the last message's (sort=recent, the default) or the count's.
func TestListChatsCountsARange(t *testing.T) {
	macZoneNewYork(t)
	sh := homeShanghai(t)()
	h := extHandler(t, extStore(t, sh, true), sh, nil, nil)

	text, isErr := callText(t, h, "list_chats", map[string]any{"from": "2026-09", "to": "2026-09", "sort": "messages"}, permission)
	want := "时间按 Asia/Shanghai（常用时区）显示\n" +
		"2026-09-01～2026-09-30，按条数排：\n" +
		"1001@chatroom（1001@chatroom）群聊：5 条，你发 1，3 天有消息，最后 2026-09-10 10:05\n" +
		"测试妈妈（wxid_test_mom）私聊：4 条，你发 1，3 天有消息，最后 2026-09-10 12:00\n"
	if isErr || text != want {
		t.Errorf("list_chats September by messages =\n%s\nwant\n%s", text, want)
	}

	for _, tc := range []struct {
		args map[string]any
		head string // the line after the zone line
		top  string // the first chat's line starts with it
	}{
		{map[string]any{"from": "2026-09-01", "to": "2026-09-30"}, "2026-09-01～2026-09-30，按最后活跃排：", "测试妈妈（"},
		{map[string]any{"from": "2026-09-01", "to": "2026-09-30", "sort": "recent"}, "2026-09-01～2026-09-30，按最后活跃排：", "测试妈妈（"},
		{map[string]any{"from": "2026-10"}, "2026-10-01～今天，按最后活跃排：", "测试妈妈（wxid_test_mom）私聊：1 条，你发 0，1 天有消息，最后 2026-10-01 09:00"},
		{map[string]any{"to": "2026-08"}, "最早～2026-08-31，按最后活跃排：", "测试妈妈群（2002@chatroom）群聊：1 条，你发 0，1 天有消息，最后 2026-08-20 10:00"},
		{map[string]any{"sort": "messages"}, "全部时间，按条数排：", "1001@chatroom（1001@chatroom）群聊：5 条"},
		{map[string]any{"sort": "messages", "limit": 1}, "全部时间，按条数排：", "1001@chatroom（"},
	} {
		text, isErr := callText(t, h, "list_chats", tc.args, permission)
		lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
		if isErr || len(lines) < 3 || lines[1] != tc.head || !strings.HasPrefix(lines[2], tc.top) {
			t.Errorf("list_chats %v (isError %v) =\n%s\nwant line 2 %q and line 3 starting %q", tc.args, isErr, text, tc.head, tc.top)
		}
		if tc.args["limit"] == 1 && len(lines) != 3 {
			t.Errorf("list_chats limit=1 listed %d chats:\n%s", len(lines)-2, text)
		}
	}

	if text, _ := callText(t, h, "list_chats", map[string]any{"from": "2027"}, permission); text != "时间按 Asia/Shanghai（常用时区）显示\n这段时间没有消息。" {
		t.Errorf("list_chats from=2027 = %q", text)
	}
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"sort": "names"}, "sort 只能是 recent 或 messages"},
		{map[string]any{"from": "2026-10-01", "to": "2026-09-30"}, "from 晚于 to。"},
	} {
		if text, isErr := callText(t, h, "list_chats", tc.args, permission); !isErr || text != tc.want {
			t.Errorf("list_chats %v = %q (isError %v), want %q", tc.args, text, isErr, tc.want)
		}
	}
}

// Until wechat.db knows the self wxid, "你发" is —, never 0.
func TestListChatsBeforeTheSelfWxidIsKnown(t *testing.T) {
	macZoneNewYork(t)
	sh := homeShanghai(t)()
	h := extHandler(t, extStore(t, sh, false), sh, nil, nil)
	text, _ := callText(t, h, "list_chats", map[string]any{"from": "2026-09", "to": "2026-09"}, permission)
	if !strings.Contains(text, "测试妈妈（wxid_test_mom）私聊：4 条，你发 —，3 天有消息") {
		t.Errorf("list_chats without the self wxid:\n%s", text)
	}
}

// The kind word of each list_chats line follows wechat.ChatKindOf.
func TestListChatsKind(t *testing.T) {
	for id, want := range map[string]string{
		"wxid_test_mom": "私聊", "1001@chatroom": "群聊", "filehelper": "发给自己", "gh_test": "其他", "weixin": "其他",
	} {
		if got := listChatsKind(id); got != want {
			t.Errorf("listChatsKind(%q) = %q, want %q", id, got, want)
		}
	}
}

// With a range or sort=messages, query still narrows the chats, before
// limit (contract §8.10, §2 item 20): by name, by id in any letter case,
// and by a contact's name for a chat without a chats row.
func TestListChatsQueryNarrowsTheCountedChats(t *testing.T) {
	macZoneNewYork(t)
	sh := homeShanghai(t)()
	h := extHandler(t, extStore(t, sh, true), sh, nil, nil)
	zone := "时间按 Asia/Shanghai（常用时区）显示\n"
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		// 测试妈妈 is second by count in September: limit 1 alone gives 1001@chatroom.
		{map[string]any{"query": "妈妈", "from": "2026-09", "to": "2026-09", "sort": "messages", "limit": 1},
			zone + "2026-09-01～2026-09-30，按条数排：\n测试妈妈（wxid_test_mom）私聊：4 条，你发 1，3 天有消息，最后 2026-09-10 12:00\n"},
		{map[string]any{"query": "CHATROOM", "sort": "messages"},
			zone + "全部时间，按条数排：\n" +
				"1001@chatroom（1001@chatroom）群聊：5 条，你发 1，3 天有消息，最后 2026-09-10 10:05\n" +
				"测试妈妈群（2002@chatroom）群聊：1 条，你发 0，1 天有消息，最后 2026-08-20 10:00\n"},
		{map[string]any{"query": "妈妈群", "sort": "messages"},
			zone + "全部时间，按条数排：\n测试妈妈群（2002@chatroom）群聊：1 条，你发 0，1 天有消息，最后 2026-08-20 10:00\n"},
		{map[string]any{"query": "无此会话", "from": "2026-09", "to": "2026-09"}, zone + "这段时间没有匹配的会话。"},
		{map[string]any{"query": "妈妈", "from": "2027"}, zone + "这段时间没有消息。"},
	} {
		if text, isErr := callText(t, h, "list_chats", tc.args, permission); isErr || text != tc.want {
			t.Errorf("list_chats %v = %q (isError %v), want %q", tc.args, text, isErr, tc.want)
		}
	}
}

// The schemas and descriptions name the new arguments.
func TestListChatsAndSearchMessagesDescribeTheNewArguments(t *testing.T) {
	defs := map[string]toolDef{}
	for _, d := range toolDefs() {
		defs[d.Name] = d
	}
	props := func(name string) map[string]any {
		var schema struct {
			Properties map[string]any `json:"properties"`
		}
		if err := json.Unmarshal(defs[name].InputSchema, &schema); err != nil {
			t.Fatalf("%s schema: %v", name, err)
		}
		return schema.Properties
	}
	for _, key := range []string{"query", "limit", "from", "to", "sort"} {
		if props("list_chats")[key] == nil {
			t.Errorf("list_chats schema lacks %q", key)
		}
	}
	if props("search_messages")["sender"] == nil {
		t.Error("search_messages schema lacks sender")
	}
	if d := defs["list_chats"].Description; !strings.HasSuffix(d, "可选 from/to（"+rangeArgs+"）和 sort（recent 按最后活跃，默认；messages 按这段时间的条数）：给了 from/to 或 sort=messages 时，每行写这段时间的条数、你发的条数、有消息的天数和最后一条的时间。") {
		t.Errorf("list_chats description: %s", d)
	}
	if d := defs["search_messages"].Description; !strings.HasSuffix(d, "可选 sender 只看某人发的：“我”、wxid、人物的名字或称呼（需要 people.read，用他对上的微信号）、微信备注或昵称。") {
		t.Errorf("search_messages description: %s", d)
	}
}

// A chat_id with messages and no chats row opens in get_messages and
// list_days (through chatArg) and narrows search_messages; a part of such an
// id opens nothing.
func TestAChatWithoutAChatsRowOpensByItsID(t *testing.T) {
	macZoneNewYork(t)
	sh := homeShanghai(t)()
	f := &fakeTimeline{}
	h := extHandler(t, extStore(t, sh, true), sh, nil, f)

	text, isErr := callText(t, h, "get_messages", map[string]any{"chat": "1001@chatroom"}, permission)
	if isErr || !strings.Contains(text, "#1 测试同事甲: 测试报价 群一") || !strings.Contains(text, "#4 测试同事乙: 测试报价 群四") || strings.Contains(text, "测试报价 一") {
		t.Errorf("get_messages chat=1001@chatroom (isError %v):\n%s", isErr, text)
	}
	text, isErr = callText(t, h, "search_messages", map[string]any{"keyword": "测试报价", "chat": "1001@chatroom"}, permission)
	if isErr || !strings.Contains(text, "1001@chatroom #1 ") || !strings.Contains(text, "1001@chatroom #4 ") || strings.Contains(text, "测试妈妈 #") {
		t.Errorf("search_messages chat=1001@chatroom (isError %v):\n%s", isErr, text)
	}
	if text, isErr := callText(t, h, "list_days", map[string]any{"chat": "1001@chatroom"}, permission); isErr || len(f.daysQs) != 1 || f.daysQs[0].ChatID != "1001@chatroom" {
		t.Errorf("list_days chat=1001@chatroom = %q (isError %v), timeline asked %+v", text, isErr, f.daysQs)
	}

	asked := len(f.daysQs)
	for _, tool := range []string{"get_messages", "list_days"} {
		if text, isErr := callText(t, h, tool, map[string]any{"chat": "1001"}, permission); !isErr || text != `找不到会话 "1001"。` {
			t.Errorf("%s chat=1001 = %q (isError %v), want the not-found answer", tool, text, isErr)
		}
	}
	if len(f.daysQs) != asked {
		t.Errorf("list_days chat=1001 asked the timeline: %+v", f.daysQs[asked:])
	}
	if text, _ := callText(t, h, "search_messages", map[string]any{"keyword": "测试报价", "chat": "1001"}, permission); text != homeZoneLineShanghai+"没有匹配的消息。" {
		t.Errorf("search_messages chat=1001 = %q, want no hits", text)
	}
}

// get_chat_media and get_messages date a chat-level image by
// chatImageMonthSQL in the home zone: with the Mac on New York time an April
// query leaves out March, an image whose only source waits for a re-read is
// listed, and of two months the earlier wins. The lines of a month are
// exactly the chat's chat_media images whose ChatMediaImages month is it,
// the images the timeline counts in undated_media.
func TestChatLevelImagesAreDatedInTheHomeZone(t *testing.T) {
	macZoneNewYork(t)
	sh := homeShanghai(t)()
	s := extStore(t, sh, true)
	root := t.TempDir()
	var chat []wechat.ChatMedia
	for _, sha := range []string{"cl-mar", "cl-apr", "cl-pend", "cl-two", "cl-bad"} {
		if err := s.UpsertMediaAsset(wechat.MediaAsset{SHA256: sha, RelPath: "cl/" + sha + ".jpg", MIME: "image/jpeg", Kind: "image", Size: 1}); err != nil {
			t.Fatal(err)
		}
		chat = append(chat, wechat.ChatMedia{ChatID: "wxid_test_mom", SHA256: sha})
	}
	for _, src := range []struct{ path, sha, status, month string }{
		{"/src/cl-mar", "cl-mar", "imported", "2025-03"},
		{"/src/cl-apr", "cl-apr", "imported", "2025-04"},
		{"/src/cl-pend", "cl-pend", "pending_decode", "2025-04"},
		{"/src/cl-two-a", "cl-two", "imported", "2025-05"},
		{"/src/cl-two-b", "cl-two", "imported", "2025-04"},
		{"/src/cl-bad", "cl-bad", "imported", "2025-13"},
	} {
		if err := s.SetMediaSourceMetadata(src.path, src.sha, 1, 1, src.status, wechat.MediaSource{Variant: "original", Month: src.month}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.ReplaceChatMedia(chat); err != nil {
		t.Fatal(err)
	}
	addMessages(t, s, wechat.Message{ChatID: "wxid_test_mom", LocalID: 9, Sender: "wxid_test_mom", Kind: "text", Text: "测试四月", SentAt: time.Date(2025, 4, 15, 9, 0, 0, 0, sh)})
	h := NewHandler(Deps{Wechat: s, WechatMediaRoot: root, WechatSelf: extSelf, Secret: testSecret, Home: func() *time.Location { return sh }})

	chatLevel := func(text string) []string {
		var out []string
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, "只能确定属于这个会话") {
				out = append(out, line)
			}
		}
		sort.Strings(out)
		return out
	}
	images, err := s.ChatMediaImages()
	if err != nil {
		t.Fatal(err)
	}
	for _, month := range []string{"2025-03", "2025-04", "2025-05"} {
		var want []string
		for _, im := range images {
			if im.ChatID == "wxid_test_mom" && im.Month == month {
				want = append(want, "["+month+"] 原图（只能确定属于这个会话）："+filepath.Join(root, "cl", im.SHA256+".jpg"))
			}
		}
		sort.Strings(want)
		text, isErr := callText(t, h, "get_chat_media", map[string]any{"chat": "测试妈妈", "kind": "image", "from": month, "to": month}, permission)
		if got := chatLevel(text); isErr || strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("get_chat_media %s (isError %v): chat-level lines\n%s\nwant\n%s", month, isErr, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
	text, _ := callText(t, h, "get_chat_media", map[string]any{"chat": "测试妈妈", "kind": "image", "from": "2025-04-01", "to": "2025-04-30"}, permission)
	if got := chatLevel(text); len(got) != 3 || strings.Contains(text, "cl-mar") {
		t.Errorf("get_chat_media April must list cl-apr, cl-pend and cl-two, not March's:\n%s", text)
	}
	text, _ = callText(t, h, "get_messages", map[string]any{"chat": "测试妈妈", "from": "2025-04-01", "to": "2025-04-30"}, permission)
	if !strings.Contains(text, "另有 3 张图片只能确定属于这个会话") {
		t.Errorf("get_messages April must count the three April chat-level images:\n%s", text)
	}
}

// senderPeople: 妈妈 is linked to wxid_test_mom (and a phone contact),
// 张伟 to nothing, 测试我 is me, 小李 names two people.
func senderPeople() *fakePeople {
	mom := faces.PersonSummary{Key: "p-test-mom", Name: "测试妈妈本名", Aliases: []string{"妈妈"}, Links: []faces.LinkInfo{
		{Kind: personal.LinkPhoneContact, Ref: "12", Name: "测试妈妈"},
		{Kind: personal.LinkWechat, Ref: "wxid_test_mom", Name: "测试妈妈"},
	}}
	zhang := faces.PersonSummary{Key: "p-test-zhang", Name: "测试张伟"}
	me := faces.PersonSummary{Key: "p-test-me", Name: "测试我", IsMe: true}
	return &fakePeople{
		cards: map[string]faces.PersonCard{mom.Key: {PersonSummary: mom}, zhang.Key: {PersonSummary: zhang}, me.Key: {PersonSummary: me}},
		resolve: map[string]faces.Resolution{
			"妈妈":  {Key: mom.Key, Label: "测试妈妈本名"},
			"张伟":  {Key: zhang.Key, Label: "测试张伟"},
			"测试我": {Key: me.Key, Label: "测试我"},
			"小李": {Candidates: []faces.PersonSummary{
				{Key: "p-test-li1", Name: "小李甲", Photos: 3},
				{Key: "p-test-li2", Name: "小李乙", Photos: 2},
			}},
		},
	}
}

// sender= keeps one sender's messages, read in the contract §8.10 order,
// for text and picture hits alike.
func TestSearchMessagesBySender(t *testing.T) {
	macZoneNewYork(t)
	sh := homeShanghai(t)()
	s := extStore(t, sh, true)
	people := senderPeople()
	h := extHandler(t, s, sh, people, nil)
	search := func(sender, keyword string, perms ...string) (string, bool) {
		t.Helper()
		return callText(t, h, "search_messages", map[string]any{"keyword": keyword, "sender": sender}, perms...)
	}
	all := []string{"测试报价 一", "测试报价 二", "测试报价 三", "测试报价 十月", "测试报价 群一", "测试报价 群二", "测试报价 群三", "测试报价 群四", "测试报价 八月"}
	for _, tc := range []struct {
		sender string
		perms  []string
		want   string // which of all are listed, in all's order
	}{
		{"", []string{permission}, strings.Join(all, "、")},
		{"我", []string{permission}, "测试报价 三、测试报价 群二"},
		{"wxid_test_c1", []string{permission}, "测试报价 群一、测试报价 八月"},
		{"wxid_test_c3", []string{permission}, "测试报价 群三"},
		{"妈妈", []string{permission, peopleReadPermission}, "测试报价 一、测试报价 二、测试报价 十月"},
		{"测试我", []string{permission, peopleReadPermission}, "测试报价 三、测试报价 群二"},
		{"测试妈妈", []string{permission, peopleReadPermission}, "测试报价 一、测试报价 二、测试报价 十月"},
		{"测试同事乙", []string{permission}, "测试报价 群四"},
	} {
		text, isErr := search(tc.sender, "测试报价", tc.perms...)
		var listed []string
		for _, line := range all {
			if strings.Contains(text, line) {
				listed = append(listed, line)
			}
		}
		if got := strings.Join(listed, "、"); isErr || got != tc.want {
			t.Errorf("sender=%q (isError %v) lists %q, want %q:\n%s", tc.sender, isErr, got, tc.want, text)
		}
	}

	_, _, candidates, _ := resolvePerson(people, peopleOwner, "小李")
	for _, tc := range []struct {
		sender string
		perms  []string
		want   string
	}{
		{"张伟", []string{permission, peopleReadPermission}, "测试张伟还没有对上微信联系人，可以直接给 wxid 或微信备注"},
		{"小李", []string{permission, peopleReadPermission}, candidates},
		{"测试同事", []string{permission}, "\"测试同事\" 对应多个微信联系人，请用 wxid：\n- 测试同事甲（wxid_test_c1）\n- 测试同事乙（wxid_test_c2）\n"},
		{"无此人", []string{permission, peopleReadPermission}, `找不到发言人 "无此人"。可以写 我、wxid、人物的名字或称呼、微信备注或昵称。`},
	} {
		if text, isErr := search(tc.sender, "测试报价", tc.perms...); !isErr || text != tc.want {
			t.Errorf("sender=%q = %q (isError %v), want %q", tc.sender, text, isErr, tc.want)
		}
	}
	if !strings.HasPrefix(candidates, "\"小李\" 对应多个人物") {
		t.Errorf("resolvePerson's candidate text changed: %q", candidates)
	}

	// Without people.read a name is never looked up as a person.
	people.calls = nil
	if _, isErr := search("测试妈妈", "测试报价", permission); isErr || len(people.calls) != 0 {
		t.Errorf("sender without people.read asked the people service: %v", people.calls)
	}

	// Picture hits are filtered by their message's sender too.
	text, isErr := search("wxid_test_mom", "测试发票", permission)
	if isErr || !strings.Contains(text, "测试妈妈 #4 ") || strings.Contains(text, "1001@chatroom #5") {
		t.Errorf("sender=wxid_test_mom keyword=测试发票 (isError %v):\n%s", isErr, text)
	}
	if text, _ := search("", "测试发票", permission); !strings.Contains(text, "测试妈妈 #4 ") || !strings.Contains(text, "1001@chatroom #5 ") {
		t.Errorf("keyword=测试发票 without sender must list both pictures:\n%s", text)
	}

	unknown := extHandler(t, extStore(t, sh, false), sh, nil, nil)
	if text, isErr := callText(t, unknown, "search_messages", map[string]any{"keyword": "测试报价", "sender": "我"}, permission); !isErr || text != "还不知道你本人的微信号（微信同步还没读到你发的消息），sender=我 暂时不能用" {
		t.Errorf("sender=我 before the self wxid is known = %q (isError %v)", text, isErr)
	}
}
