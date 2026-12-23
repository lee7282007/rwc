package mcp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/wechat"
)

// wechatView renders WeChat data for AI tools: who said each message, and
// where each message's file is on this machine or why it cannot be opened.
type wechatView struct {
	store     *wechat.Store
	mediaRoot string         // <data_dir>/wechat-media; "" when media import is off
	self      string         // the account's folder name, e.g. wxid_abc_1f2e
	loc       *time.Location // the home zone: times are shown in it, dates read in it
}

// formatMessages writes "[time] #id speaker: text" per message, the chat's
// name first when withChat, plus a line under each message that has a file.
func (v wechatView) formatMessages(msgs []wechat.Message, withChat bool) (string, error) {
	senders := make([]string, 0, len(msgs))
	chats := make([]string, 0, len(msgs))
	for _, m := range msgs {
		senders = append(senders, m.Sender)
		chats = append(chats, m.ChatID)
	}
	names, err := v.store.ContactNames(senders)
	if err != nil {
		return "", err
	}
	chatNames := map[string]string{}
	if withChat {
		if chatNames, err = v.store.ChatNames(chats); err != nil {
			return "", err
		}
	}
	var b strings.Builder
	for _, m := range msgs {
		hint, hasHint, err := v.store.MessageHint(m.ChatID, m.LocalID)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "[%s] ", m.SentAt.In(v.loc).Format("2006-01-02 15:04"))
		if withChat {
			fmt.Fprintf(&b, "%s ", orID(chatNames[m.ChatID], m.ChatID))
		}
		fmt.Fprintf(&b, "#%d ", m.LocalID)
		if who := v.speaker(m.Sender, names); who != "" {
			fmt.Fprintf(&b, "%s: ", who)
		}
		b.WriteString(messageText(m, hint, hasHint))
		b.WriteString("\n")
		if line := v.mediaLine(m, hint, hasHint); line != "" {
			fmt.Fprintf(&b, "    %s\n", line)
		}
		label, text, err := v.stillText(m.Media)
		if err != nil {
			return "", err
		}
		if text != "" {
			fmt.Fprintf(&b, "    %s：%s\n", label, shortText(text))
		}
		heard, err := v.heardText(m.Media)
		if err != nil {
			return "", err
		}
		if heard != "" {
			fmt.Fprintf(&b, "    转写：%s\n", heard)
		}
	}
	return b.String(), nil
}

// stillText is the text read from a message's picture, with how to label
// it: an image's clearest version first, else any other version read; a
// video's cover, else its thumbnail.
func (v wechatView) stillText(links []wechat.MediaLink) (label, text string, err error) {
	best, ok := wechat.BestLink(links)
	if !ok {
		return "", "", nil
	}
	var stills []wechat.MediaLink
	switch best.Kind {
	case "image":
		label, stills = "图中文字", append([]wechat.MediaLink{best}, links...)
	case "video":
		label = "封面文字"
		for _, variant := range []string{"cover", "thumb"} {
			for _, link := range links {
				if link.Variant == variant {
					stills = append(stills, link)
				}
			}
		}
	}
	for _, link := range stills {
		text, _, read, err := v.store.ImageText(link.SHA256)
		if err != nil || read {
			return label, text, err
		}
	}
	return "", "", nil
}

// heardText is what was said in a message's voice or video file, on one
// line, or a note that nothing was said; "" before it is transcribed.
func (v wechatView) heardText(links []wechat.MediaLink) (string, error) {
	for _, link := range links {
		if !isHeard(link) {
			continue
		}
		tr, ok, err := v.store.Transcript(link.SHA256)
		if err != nil || !ok {
			return "", err
		}
		if tr.Text == "" {
			return "（没有说话内容）", nil
		}
		return shortText(tr.Text), nil
	}
	return "", nil
}

// isHeard reports a file that is transcribed: voice audio, or a video file
// itself (not its cover or thumbnail).
func isHeard(link wechat.MediaLink) bool {
	return link.Kind == "voice" || link.Kind == "video" && link.Variant == "original"
}

// maxShortTextRunes caps the image text or transcript shown per message in a
// listing.
const maxShortTextRunes = 200

// shortText puts text on one line and cuts it to maxShortTextRunes, pointing
// to the full text.
func shortText(text string) string {
	oneLine := []rune(strings.Join(strings.Fields(strings.ReplaceAll(text, "\n", " / ")), " "))
	if len(oneLine) <= maxShortTextRunes {
		return string(oneLine)
	}
	return string(oneLine[:maxShortTextRunes]) + "…（全文用 get_message_media 查看）"
}

// speaker is "我" for the account's own messages, else the sender's name.
func (v wechatView) speaker(sender string, names map[string]string) string {
	if sender == "" {
		return ""
	}
	if wechat.IsSelf(sender, v.self) {
		return "我"
	}
	return orID(names[sender], sender)
}

func orID(name, id string) string {
	if name != "" {
		return name
	}
	return id
}

// messageText adds the duration to voice and video placeholders.
func messageText(m wechat.Message, hint wechat.MediaHint, hasHint bool) string {
	if !hasHint || hint.DurationMS <= 0 {
		return m.Text
	}
	switch hint.Kind {
	case "voice":
		return "[语音 " + durationLabel(hint.DurationMS) + "]"
	case "video":
		return "[视频 " + durationLabel(hint.DurationMS) + "]"
	}
	return m.Text
}

func durationLabel(ms int64) string {
	secs := (ms + 500) / 1000
	if secs < 60 {
		return fmt.Sprintf("%d秒", secs)
	}
	return fmt.Sprintf("%d分%d秒", secs/60, secs%60)
}

// mediaLine says where a message's most useful file version is, or why the
// message has none to open.
func (v wechatView) mediaLine(m wechat.Message, hint wechat.MediaHint, hasHint bool) string {
	best, ok := wechat.BestLink(m.Media)
	switch {
	case ok:
		return v.fileLine(best, videoNote(best))
	case !hasHint:
		return ""
	case hint.Kind == "voice":
		return "语音尚未导出"
	default:
		return "本机没有这条消息的文件（没下载过或已被微信清理）"
	}
}

// videoNote flags a video message whose best file is only a still.
func videoNote(link wechat.MediaLink) string {
	if link.Kind == "video" && (link.Variant == "cover" || link.Variant == "thumb") {
		return "视频本身没下载"
	}
	return ""
}

// fileLine names a file version, with note in parentheses when set, and
// gives where it is.
func (v wechatView) fileLine(link wechat.MediaLink, note string) string {
	label := versionLabel(link.Kind, link.Variant)
	if strings.HasSuffix(link.RelPath, ".preview.png") {
		label += "（WXGF 首帧预览，完整原件已保留）"
	}
	if note != "" {
		label += "（" + note + "）"
	}
	return label + "：" + v.location(link.RelPath)
}

// location is a file's absolute path, or why it cannot be opened now.
func (v wechatView) location(rel string) string {
	switch {
	case v.mediaRoot == "":
		return "媒体导入未开启"
	case !isDir(v.mediaRoot):
		return "文件暂时不可用（移动硬盘未连接）"
	case strings.EqualFold(filepath.Ext(rel), ".dat"):
		return "微信加密格式，解码前无法查看"
	}
	return filepath.Join(v.mediaRoot, rel)
}

func versionLabel(kind, variant string) string {
	switch kind {
	case "image":
		switch variant {
		case "hd":
			return "高清图"
		case "thumb":
			return "缩略图"
		}
		return "原图"
	case "video":
		switch variant {
		case "cover":
			return "视频封面"
		case "thumb":
			return "视频缩略图"
		}
		return "视频"
	case "voice":
		return "语音（SILK 格式）"
	}
	return "文件"
}

func methodLabel(method string) string {
	switch method {
	case "content_md5":
		return "内容校验"
	case "file_key":
		return "文件名键"
	case "unique_name_size":
		return "文件名和大小"
	}
	return method
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
