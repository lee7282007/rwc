package mcp

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/wechat"
)

// toDayStore holds one private chat, 测试妈妈, with a message at each edge
// of the ranges below (home zone Asia/Shanghai): the last second of 2025, the
// last second of August 2026, the first second of September, the last second
// of 30 September and the first second of October. #6 and #7 are pictures
// sent at the last second of 30 September and the first of October.
func toDayStore(t *testing.T, sh *time.Location) *wechat.Store {
	t.Helper()
	s, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.UpsertContacts([]wechat.Contact{{WxID: "wxid_test_mom", Remark: "测试妈妈"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertChats([]wechat.Chat{{ID: "wxid_test_mom", DisplayName: "测试妈妈", LastAt: time.Date(2026, 10, 1, 0, 0, 0, 0, sh)}}); err != nil {
		t.Fatal(err)
	}
	msg := func(id int64, at time.Time, kind, text string) wechat.Message {
		return wechat.Message{ChatID: "wxid_test_mom", LocalID: id, Sender: "wxid_test_mom", Kind: kind, Text: text, SentAt: at}
	}
	addMessages(t, s,
		msg(1, time.Date(2025, 12, 31, 23, 59, 59, 0, sh), "text", "测试报价 去年最后一秒"),
		msg(2, time.Date(2026, 8, 31, 23, 59, 59, 0, sh), "text", "测试报价 八月最后一秒"),
		msg(3, time.Date(2026, 9, 1, 0, 0, 0, 0, sh), "text", "测试报价 九月第一秒"),
		msg(4, time.Date(2026, 9, 30, 23, 59, 59, 0, sh), "text", "测试报价 九月最后一秒"),
		msg(5, time.Date(2026, 10, 1, 0, 0, 0, 0, sh), "text", "测试报价 十月第一秒"),
		msg(6, time.Date(2026, 9, 30, 23, 59, 59, 0, sh), "image", "[图片]"),
		msg(7, time.Date(2026, 10, 1, 0, 0, 0, 0, sh), "image", "[图片]"),
	)
	linkFile(t, s, "wxid_test_mom", 6, "sha-sep30", "2026-09/sep30.jpg", "image", "original", "2026-09")
	linkFile(t, s, "wxid_test_mom", 7, "sha-oct01", "2026-10/oct01.jpg", "image", "original", "2026-10")
	return s
}

// toDayCall calls a WeChat tool and returns its text and isError.
func toDayCall(t *testing.T, h http.Handler, name string, args map[string]any) (string, bool) {
	t.Helper()
	res := decodeResult(t, do(t, h, "tools/call", map[string]any{"name": name, "arguments": args}))
	content, _ := res["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("%s returned no content: %v", name, res)
	}
	text, _ := content[0].(map[string]any)["text"].(string)
	isErr, _ := res["isError"].(bool)
	return text, isErr
}

// A date-only "to" includes that whole day in the home zone (it used to stop
// at that day's 00:00:00), with the Mac on New York time.
func TestWechatToolsDateOnlyToIncludesTheDay(t *testing.T) {
	macZoneNewYork(t)
	home := homeShanghai(t)
	h := NewHandler(Deps{Wechat: toDayStore(t, home()), Secret: testSecret, Home: home})

	for _, tc := range []struct {
		tool string
		args map[string]any
		in   string // the 23:59:59 item, which must be listed
		out  string // the next 00:00:00 item, which must not
	}{
		{"get_messages", map[string]any{"chat": "测试妈妈", "to": "2026-09-30"}, "九月最后一秒", "十月第一秒"},
		{"get_messages", map[string]any{"chat": "测试妈妈", "from": "2026-09-30", "to": "2026-09-30"}, "九月最后一秒", "十月第一秒"},
		{"search_messages", map[string]any{"keyword": "测试报价", "to": "2026-09-30"}, "九月最后一秒", "十月第一秒"},
		{"get_chat_media", map[string]any{"chat": "测试妈妈", "to": "2026-09-30"}, "] #6 原图", "#7"},
	} {
		text, isErr := toDayCall(t, h, tc.tool, tc.args)
		if isErr || !strings.Contains(text, tc.in) || strings.Contains(text, tc.out) {
			t.Errorf("%s %v (isError %v) must list %q and not %q:\n%s", tc.tool, tc.args, isErr, tc.in, tc.out, text)
		}
	}
}

// from/to also take a year (YYYY) or a month (YYYY-MM): a year or month
// "from" starts at its first second, a year or month "to" ends at its last.
func TestWechatToolsTakeYearsAndMonths(t *testing.T) {
	macZoneNewYork(t)
	home := homeShanghai(t)
	h := NewHandler(Deps{Wechat: toDayStore(t, home()), Secret: testSecret, Home: home})

	for _, tc := range []struct {
		args    map[string]any
		in, out []string
	}{
		{map[string]any{"from": "2026"}, []string{"八月最后一秒", "十月第一秒"}, []string{"去年最后一秒"}},
		{map[string]any{"from": "2026-09"}, []string{"九月第一秒", "十月第一秒"}, []string{"八月最后一秒"}},
		{map[string]any{"from": "2026-09", "to": "2026-09"}, []string{"九月第一秒", "九月最后一秒"}, []string{"八月最后一秒", "十月第一秒"}},
		{map[string]any{"to": "2025"}, []string{"去年最后一秒"}, []string{"八月最后一秒"}},
	} {
		for _, tool := range []string{"get_messages", "search_messages"} {
			args := map[string]any{"chat": "测试妈妈", "keyword": "测试报价"}
			for k, v := range tc.args {
				args[k] = v
			}
			text, isErr := toDayCall(t, h, tool, args)
			if isErr {
				t.Errorf("%s %v: isError:\n%s", tool, tc.args, text)
				continue
			}
			for _, want := range tc.in {
				if !strings.Contains(text, want) {
					t.Errorf("%s %v lacks %q:\n%s", tool, tc.args, want, text)
				}
			}
			for _, not := range tc.out {
				if strings.Contains(text, not) {
					t.Errorf("%s %v must not list %q:\n%s", tool, tc.args, not, text)
				}
			}
		}
	}
	if text, isErr := toDayCall(t, h, "get_chat_media", map[string]any{"chat": "测试妈妈", "from": "2026-10"}); isErr ||
		!strings.Contains(text, "] #7 原图") || strings.Contains(text, "#6") {
		t.Errorf("get_chat_media from=2026-10 (isError %v):\n%s", isErr, text)
	}
}

// A reversed range and a malformed date are refused with the same texts by
// all three tools.
func TestWechatToolsRefuseBadRanges(t *testing.T) {
	macZoneNewYork(t)
	home := homeShanghai(t)
	h := NewHandler(Deps{Wechat: toDayStore(t, home()), Secret: testSecret, Home: home})

	for _, tool := range []string{"get_messages", "search_messages", "get_chat_media"} {
		for _, tc := range []struct {
			args map[string]any
			want string
		}{
			{map[string]any{"from": "2026-10-01", "to": "2026-09-30"}, "from 晚于 to。"},
			{map[string]any{"from": "2026-13"}, "from 时间格式错误，用 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC3339。"},
			{map[string]any{"to": "10/01"}, "to 时间格式错误，用 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC3339。"},
		} {
			args := map[string]any{"chat": "测试妈妈", "keyword": "测试报价"}
			for k, v := range tc.args {
				args[k] = v
			}
			if text, isErr := toDayCall(t, h, tool, args); !isErr || text != tc.want {
				t.Errorf("%s %v = %q (isError %v), want %q", tool, tc.args, text, isErr, tc.want)
			}
		}
	}
}
