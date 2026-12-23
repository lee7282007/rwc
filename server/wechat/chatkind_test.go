package wechat

import "testing"

func TestChatKindOfFollowsTheTimelineRules(t *testing.T) {
	cases := []struct {
		id      string
		kind    string
		counted bool
	}{
		{"wxid_test_mom", ChatPrivate, true},
		{"filehelper", ChatSelf, true},
		{"1001@chatroom", ChatGroup, true},
		{"test_partner@openim", ChatPrivate, true},
		{"gh_test_news", "", false},
		{"weixin", "", false},
		{"notifymessage", "", false},
		{"@placeholder_foldgroup", "", false},
		{"wxid_without_a_chats_row", ChatPrivate, true}, // the id alone decides: no chats row is needed
		{"weixin_friend", ChatPrivate, true},            // only the exact system id is left out
	}
	for _, c := range cases {
		kind, counted := ChatKindOf(c.id)
		if kind != c.kind || counted != c.counted {
			t.Errorf("ChatKindOf(%q) = %q, %v; want %q, %v", c.id, kind, counted, c.kind, c.counted)
		}
	}
}
