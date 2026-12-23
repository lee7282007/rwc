package wechat

import "strings"

// Chat kinds as the timeline counts them (contract §7.2).
const (
	ChatPrivate = "private"
	ChatGroup   = "group"
	ChatSelf    = "self" // 文件传输助手
	FileHelper  = "filehelper"
)

// systemChats are WeChat's own conversations: the timeline leaves them out.
var systemChats = map[string]bool{
	"weixin": true, "notifymessage": true, "fmessage": true, "medianote": true, "floatbottle": true,
	"newsapp": true, "qqmail": true, "qmessage": true, "tmessage": true, "brandsessionholder": true,
	"brandservicesessionholder": true, "opencustomerservicemsg": true, "notification_messages": true,
	"@placeholder_foldgroup": true,
}

// ChatKindOf classifies a chat by its id (contract §7.2). counted is false
// for official accounts and system chats, which the timeline leaves out.
// Group chats end in "@chatroom", as the import tells them apart
// (reader.go); every other id is a private chat, "@openim" contacts and
// chat ids without a chats row included.
func ChatKindOf(chatID string) (kind string, counted bool) {
	switch {
	case chatID == FileHelper:
		return ChatSelf, true
	case strings.HasSuffix(chatID, "@chatroom"):
		return ChatGroup, true
	case strings.HasPrefix(chatID, "gh_"), systemChats[chatID]:
		return "", false
	}
	return ChatPrivate, true
}
