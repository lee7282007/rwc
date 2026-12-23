package mcp

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// pwServer serves the people tools from p with WeChat on (a store of its
// own), the Mac on New York time and the home zone Asia/Shanghai.
func pwServer(t *testing.T, p *fakePeople) (http.Handler, *wechat.Store) {
	t.Helper()
	macZoneNewYork(t)
	ws, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	return NewHandler(Deps{Wechat: ws, Media: Media{People: p}, Secret: testSecret, Home: homeShanghai(t)}), ws
}

// pwSetSelf stores one message the node's own account (wxid_test_self) sent
// and records the account, so Self() knows the wxid.
func pwSetSelf(t *testing.T, ws *wechat.Store) {
	t.Helper()
	if _, err := ws.InsertMessages([]wechat.Message{{ChatID: "wxid_test_mom", LocalID: 2, Sender: "wxid_test_self", Kind: "text",
		Text: "测试消息", SentAt: time.Date(2020, 1, 5, 2, 0, 0, 0, time.UTC)}}); err != nil {
		t.Fatal(err)
	}
	if err := ws.SetSelf("wxid_test_self_9f3a"); err != nil {
		t.Fatal(err)
	}
}

func TestGetPersonPrivateChatLines(t *testing.T) {
	momCard := faces.PersonCard{PersonSummary: faces.PersonSummary{Key: keyMom, Name: "测试妈妈", Links: []faces.LinkInfo{
		{Kind: personal.LinkWechat, Ref: "wxid_test_mom", Name: "老妈"},
		{Kind: personal.LinkPhoneContact, Ref: "12", Name: "测试妈妈"},
		{Kind: personal.LinkWechat, Ref: "wxid_test_mom2"},
	}}}
	meCard := faces.PersonCard{PersonSummary: faces.PersonSummary{Key: keyMe, Name: "测试本人", IsMe: true, Links: []faces.LinkInfo{
		{Kind: personal.LinkWechat, Ref: "wxid_test_self", Name: "本人账号", Auto: true},
		{Kind: personal.LinkWechat, Ref: "wxid_test_mom", Name: "老妈"},
	}}}
	p := &fakePeople{
		named:   []faces.PersonSummary{meCard.PersonSummary},
		resolve: map[string]faces.Resolution{"妈妈": {Key: keyMom, Label: "测试妈妈"}, "我": {Key: keyMe, Label: "测试本人"}},
		cards:   map[string]faces.PersonCard{keyMom: momCard, keyMe: meCard},
		status:  faces.Status{Enabled: true, Clustered: true},
	}
	h, ws := pwServer(t, p)
	// 测试妈妈's private chat: 2020-01-01 00:30 in Shanghai (still 2019 in New
	// York), two more in January 2020, two in March 2021 (the last at 21:14),
	// then 1,200 in June 2022; one message of hers in a group does not count.
	at := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, time.UTC) }
	msgs := []wechat.Message{
		{ChatID: "wxid_test_mom", LocalID: 1, Sender: "wxid_test_mom", Kind: "text", Text: "测试消息", SentAt: at(2019, 12, 31, 16, 30)},
		{ChatID: "wxid_test_mom", LocalID: 3, Sender: "wxid_test_mom", Kind: "text", Text: "测试消息", SentAt: at(2020, 1, 6, 2, 0)},
		{ChatID: "wxid_test_mom", LocalID: 4, Sender: "wxid_test_self", Kind: "text", Text: "测试消息", SentAt: at(2021, 3, 1, 2, 0)},
		{ChatID: "wxid_test_mom", LocalID: 5, Sender: "wxid_test_mom", Kind: "text", Text: "测试消息", SentAt: at(2021, 3, 2, 13, 14)},
		{ChatID: "1001@chatroom", LocalID: 1, Sender: "wxid_test_mom", Kind: "text", Text: "测试消息", SentAt: at(2026, 10, 1, 2, 0)},
	}
	for i := 0; i < 1200; i++ {
		msgs = append(msgs, wechat.Message{ChatID: "wxid_test_mom", LocalID: int64(100 + i), Sender: "wxid_test_mom", Kind: "text",
			Text: "测试消息", SentAt: at(2022, 6, 1, 0, 0).Add(time.Duration(i) * time.Minute)})
	}
	if _, err := ws.InsertMessages(msgs); err != nil {
		t.Fatal(err)
	}
	head := homeZoneLineShanghai + "测试妈妈\n照片：0 张（照片已删除）\n"
	linked := "微信：老妈（wxid_test_mom）\n通讯录：已对上（查看需要 contacts.read）\n微信：（名字未知）（wxid_test_mom2）\n"
	chats := func(total, in2020, mine string) string {
		return "微信私聊（老妈）：共 " + total + " 条，你发 " + mine + "；2020 年 " + in2020 + " · 2021 年 2 · 2022 年 1,200；" +
			"最近一次 2022-06-02 03:59；最多的一个月 2022-06（1,200 条）\n" +
			"微信私聊（wxid_test_mom2）：还没有消息\n"
	}

	// The self wxid is not known yet: 你发 —.
	text, isErr := callText(t, h, "get_person", map[string]any{"person": "妈妈"}, peopleReadPermission, permission)
	if want := head + linked + chats("1,204", "2", "—"); isErr || text != want {
		t.Fatalf("get_person before the self wxid:\n%s\nwant:\n%s", text, want)
	}

	pwSetSelf(t, ws) // adds one message from me in January 2020
	text, _ = callText(t, h, "get_person", map[string]any{"person": "妈妈"}, peopleReadPermission, permission)
	if want := head + linked + chats("1,205", "3", "2"); text != want {
		t.Fatalf("get_person:\n%s\nwant:\n%s", text, want)
	}

	// Without wechat.read: no private-chat lines, and the WeChat links unnamed.
	text, _ = callText(t, h, "get_person", map[string]any{"person": "妈妈"}, peopleReadPermission)
	if want := head + "微信：已对上（查看需要 wechat.read）\n通讯录：已对上（查看需要 contacts.read）\n微信：已对上（查看需要 wechat.read）\n"; text != want {
		t.Fatalf("get_person without wechat.read:\n%s\nwant:\n%s", text, want)
	}

	// Never for "我": the automatic link reads the same for every token.
	text, _ = callText(t, h, "get_person", map[string]any{"person": "我"}, peopleReadPermission, permission)
	if want := homeZoneLineShanghai + "测试本人（我）\n照片：0 张（照片已删除）\n微信：本人账号（自动）\n微信：老妈（wxid_test_mom）\n"; text != want {
		t.Fatalf("get_person 我:\n%s\nwant:\n%s", text, want)
	}
	text, _ = callText(t, h, "list_people", map[string]any{}, peopleReadPermission)
	if want := homeZoneLineShanghai + "测试本人（我）  照片 0 张\n    还没有照片\n    微信：本人账号（自动）   微信：已对上（查看需要 wechat.read）\n"; text != want {
		t.Fatalf("list_people:\n%s\nwant:\n%s", text, want)
	}

	// WeChat off: no private-chat lines.
	off := peopleMCP(t, p)
	text, _ = callText(t, off, "get_person", map[string]any{"person": "妈妈"}, peopleReadPermission, permission)
	if want := head + linked; text != want {
		t.Fatalf("get_person with WeChat off:\n%s\nwant:\n%s", text, want)
	}
}

func TestLinkTextNamesTheAutomaticLink(t *testing.T) {
	auto := faces.LinkInfo{Kind: personal.LinkWechat, Ref: "wxid_test_self", Name: "本人账号", Auto: true}
	for _, perms := range []map[string]bool{{}, {permission: true}} {
		if got := linkText(auto, perms); got != "微信：本人账号（自动）" {
			t.Errorf("linkText(auto, %v) = %q", perms, got)
		}
	}
}

func TestLinkPersonDescription(t *testing.T) {
	const want = "把人物对上手机通讯录或微信里的联系人，remove 为 true 时取消对上。只在用户在对话里明确说出对应关系时调用（如“妈妈就是微信里备注老妈的那个”）；不要根据名字相像、聊天内容或照片自己判断后调用。person 必填；contact 必填：search_contacts 给出的 id（如 ct12，需要 contacts.read），或微信的 wxid、备注、昵称（需要 wechat.read；备注或昵称要和联系人的完全一样，同名的不止一个时不会写入）。一个微信联系人只能对上一个人。"
	for _, d := range peopleWriteToolDefs() {
		if d.Name == "link_person" {
			if d.Description != want {
				t.Fatalf("link_person description:\n%s\nwant:\n%s", d.Description, want)
			}
			return
		}
	}
	t.Fatal("no link_person tool")
}

func TestGetPersonDescriptionNamesThePrivateChatLines(t *testing.T) {
	const want = "查看一个人物：每年照片数、第一次和最近一次出现的时间地点与当天照片数、最近一次与“我”的合照、常出现的地点、常一起出现的人、最近几张照片（预览路径）、对上的联系人；对上了微信的人另有每年私聊条数、最近一次和最多的一个月（需要 wechat.read）。person 必填：名字、称呼、“我”或“未命名 #编号”；名字有歧义时返回候选，不会猜。recent 为最近照片张数，默认 5，最多 20。“上次见面”看最近一次出现和最近一次与我的合照。时间按常用时区（桌面端设置里的时区，结果第一行写明）显示。"
	for _, d := range peopleReadToolDefs() {
		if d.Name == "get_person" {
			if d.Description != want {
				t.Fatalf("get_person description:\n%s\nwant:\n%s", d.Description, want)
			}
			return
		}
	}
	t.Fatal("no get_person tool")
}

func TestLinkPersonFindsAWechatContactByRemarkOrNick(t *testing.T) {
	p := &fakePeople{
		resolve: map[string]faces.Resolution{"妈妈": {Key: keyMom, Label: "测试妈妈"}},
		cards: map[string]faces.PersonCard{keyMom: {PersonSummary: faces.PersonSummary{Key: keyMom, Name: "测试妈妈",
			Links: []faces.LinkInfo{{Kind: personal.LinkWechat, Ref: "wxid_test_gone"}}}}},
		summary: "对上联系人：测试妈妈 ↔ 老妈", contact: "老妈",
	}
	h, ws := pwServer(t, p)
	if err := ws.UpsertContacts([]wechat.Contact{
		{WxID: "wxid_test_mom", Remark: "老妈", Nick: "测试妈妈"},
		{WxID: "wxid_test_aunt1", Remark: "阿姨"},
		{WxID: "wxid_test_aunt2", Nick: "阿姨"},
		{WxID: "wxid_test_wang", Remark: "王秀兰", Nick: "兰兰"},
		{WxID: "wxid_test_li", Remark: "李秀兰"},
		{WxID: "1001@chatroom", Nick: "老妈", IsGroup: true},
		{WxID: "gh_test_mom", Nick: "老妈"},
	}); err != nil {
		t.Fatal(err)
	}
	pwSetSelf(t, ws)
	link := func(contact string, remove bool) (string, bool) {
		args := map[string]any{"person": "妈妈", "contact": contact}
		if remove {
			args["remove"] = true
		}
		return callText(t, h, "link_person", args, peopleWritePermission, permission)
	}

	// Exactly one person contact with that remark or nick (the group and the
	// official account do not count): written with its wxid.
	if text, isErr := link("老妈", false); isErr || text != "已把 测试妈妈 对上微信联系人 老妈（wxid_test_mom）。" {
		t.Fatalf("remark = %q, %v", text, isErr)
	}
	if _, isErr := link(" 测试妈妈 ", false); isErr {
		t.Fatal("nick refused")
	}
	if _, isErr := link("wxid_test_wang", false); isErr {
		t.Fatal("wxid refused")
	}
	for _, c := range []struct{ contact, want string }{
		{"阿姨", "备注或昵称是 \"阿姨\" 的微信联系人不止一个：\n- 阿姨（wxid_test_aunt1）\n- 阿姨（wxid_test_aunt2）\n请确认是哪一个，再用 wxid 写入。"},
		{"秀兰", "没有备注或昵称正好是 \"秀兰\" 的微信联系人，包含它的有：\n- 李秀兰（wxid_test_li）\n- 王秀兰（wxid_test_wang）\n请确认是哪一个，再用 wxid 写入。"},
		{"测试路人", "找不到微信联系人 \"测试路人\"。可以先用 get_contact 查 wxid。"},
	} {
		if text, isErr := link(c.contact, false); !isErr || text != c.want {
			t.Errorf("contact %s = %q, %v\nwant %q", c.contact, text, isErr, c.want)
		}
	}
	// The node's own account goes to the service, which refuses it in its own words.
	p.writeErr = faces.ErrSelfAccount
	if text, isErr := link("wxid_test_self", false); !isErr || text != "这是本人的微信号，已经自动对上“我”" {
		t.Fatalf("self = %q, %v", text, isErr)
	}
	p.writeErr = nil

	// remove: a ref the person is linked to is removed as given, even when
	// its contacts row is gone; anything else is resolved as for a link.
	if text, isErr := link("wxid_test_gone", true); isErr || text != "已取消 测试妈妈 与 老妈 的对应。" {
		t.Fatalf("remove a gone contact = %q, %v", text, isErr)
	}
	if _, isErr := link("老妈", true); isErr {
		t.Fatal("remove by remark refused")
	}
	if text, isErr := link("阿姨", true); !isErr || !strings.HasPrefix(text, "备注或昵称是 \"阿姨\" 的微信联系人不止一个") {
		t.Fatalf("remove with two contacts = %q, %v", text, isErr)
	}

	want := "Resolve 妈妈; Link " + keyMom + " wechat wxid_test_mom; " +
		"Resolve 妈妈; Link " + keyMom + " wechat wxid_test_mom; " +
		"Resolve 妈妈; Link " + keyMom + " wechat wxid_test_wang; " +
		"Resolve 妈妈; Resolve 妈妈; Resolve 妈妈; " +
		"Resolve 妈妈; Link " + keyMom + " wechat wxid_test_self; " +
		"Resolve 妈妈; PersonCard " + keyMom + " 0; Unlink " + keyMom + " wechat wxid_test_gone; " +
		"Resolve 妈妈; PersonCard " + keyMom + " 0; Unlink " + keyMom + " wechat wxid_test_mom; " +
		"Resolve 妈妈; PersonCard " + keyMom + " 0"
	if got := strings.Join(p.calls, "; "); got != want {
		t.Fatalf("calls = %s\nwant  %s", got, want)
	}
}
