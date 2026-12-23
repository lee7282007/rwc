package mcp

import (
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/wechat"
)

const testSelf = "wxid_me_1a2b"

// wechatHandler serves s with its media copies under root.
func wechatHandler(s *wechat.Store, root string) http.Handler {
	return NewHandler(Deps{Wechat: s, WechatMediaRoot: root, WechatSelf: testSelf, Secret: testSecret})
}

func wechatText(t *testing.T, h http.Handler, name string, args map[string]any) string {
	t.Helper()
	res := decodeResult(t, do(t, h, "tools/call", map[string]any{"name": name, "arguments": args}))
	content, _ := res["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("%s returned no content: %v", name, res)
	}
	text, _ := content[0].(map[string]any)["text"].(string)
	return text
}

// linkFile records an imported file version and, when localID > 0, links it
// to that message.
func linkFile(t *testing.T, s *wechat.Store, chatID string, localID int64, sha, rel, kind, variant, month string) {
	t.Helper()
	if err := s.UpsertMediaAsset(wechat.MediaAsset{SHA256: sha, RelPath: rel, MIME: "application/octet-stream", Kind: kind, Size: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMediaSourceMetadata("/src/"+sha, sha, 1, 1, "imported", wechat.MediaSource{Variant: variant, Month: month}); err != nil {
		t.Fatal(err)
	}
	if localID > 0 {
		if err := s.LinkMessageMedia(chatID, localID, sha, "file_key"); err != nil {
			t.Fatal(err)
		}
	}
}

func addMessages(t *testing.T, s *wechat.Store, msgs ...wechat.Message) {
	t.Helper()
	if _, err := s.InsertMessages(msgs); err != nil {
		t.Fatal(err)
	}
}

func mustContain(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Fatalf("output lacks %q:\n%s", want, text)
		}
	}
}

func TestGetMessagesShowsSpeakersAndFilePaths(t *testing.T) {
	s := newTestStore(t)
	root := t.TempDir()
	addMessages(t, s,
		wechat.Message{ChatID: "wxid_friend", LocalID: 3, Sender: "wxid_friend", Kind: "app", Text: "[文件] 报价单.pdf", SentAt: time.Unix(1700000300, 0), MediaHint: &wechat.MediaHint{Kind: "file", FileName: "报价单.pdf"}},
		wechat.Message{ChatID: "wxid_friend", LocalID: 4, Sender: "wxid_me", Kind: "voice", Text: "[语音]", SentAt: time.Unix(1700000400, 0), MediaHint: &wechat.MediaHint{Kind: "voice", DurationMS: 12000}},
	)
	linkFile(t, s, "wxid_friend", 3, "f3", "f3/f3.pdf", "file", "original", "2023-11")

	text := wechatText(t, wechatHandler(s, root), "get_messages", map[string]any{"chat": "老王"})
	mustContain(t, text, "#1 明天的报价 8500", "#3 老王: [文件] 报价单.pdf", filepath.Join(root, "f3/f3.pdf"), "#4 我: [语音 12秒]")
}

func TestGetMessagesExplainsFilesItCannotShow(t *testing.T) {
	s := newTestStore(t)
	root := t.TempDir()
	addMessages(t, s,
		wechat.Message{ChatID: "wxid_friend", LocalID: 5, Kind: "image", Text: "[图片]", SentAt: time.Unix(1700000500, 0), MediaHint: &wechat.MediaHint{Kind: "image"}},
		wechat.Message{ChatID: "wxid_friend", LocalID: 6, Kind: "image", Text: "[图片]", SentAt: time.Unix(1700000600, 0), MediaHint: &wechat.MediaHint{Kind: "image"}},
		wechat.Message{ChatID: "wxid_friend", LocalID: 7, Kind: "video", Text: "[视频]", SentAt: time.Unix(1700000700, 0), MediaHint: &wechat.MediaHint{Kind: "video", DurationMS: 80000}},
	)
	linkFile(t, s, "wxid_friend", 5, "i5", "i5/i5.dat", "image", "original", "2023-11")
	linkFile(t, s, "wxid_friend", 7, "c7", "c7/c7.jpg", "video", "cover", "2023-11")

	text := wechatText(t, wechatHandler(s, root), "get_messages", map[string]any{"chat": "老王"})
	mustContain(t, text, "原图：微信加密格式，解码前无法查看", "本机没有这条消息的文件", "#7 [视频 1分20秒]",
		"视频封面（视频本身没下载）："+filepath.Join(root, "c7/c7.jpg"))

	unplugged := wechatText(t, wechatHandler(s, filepath.Join(root, "missing")), "get_messages", map[string]any{"chat": "老王"})
	mustContain(t, unplugged, "文件暂时不可用（移动硬盘未连接）")
}

// An image the Mac holds only as a thumbnail is named a thumbnail, never the
// original; a video's cover and thumbnail likewise never read as the video.
func TestGetMessagesNamesThumbnailOnlyFilesAsThumbnails(t *testing.T) {
	s := newTestStore(t)
	root := t.TempDir()
	addMessages(t, s,
		wechat.Message{ChatID: "wxid_friend", LocalID: 5, Kind: "image", Text: "[图片]", SentAt: time.Unix(1700000500, 0), MediaHint: &wechat.MediaHint{Kind: "image"}},
		wechat.Message{ChatID: "wxid_friend", LocalID: 7, Kind: "video", Text: "[视频]", SentAt: time.Unix(1700000700, 0), MediaHint: &wechat.MediaHint{Kind: "video", DurationMS: 80000}},
	)
	linkFile(t, s, "wxid_friend", 5, "i5t", "i5/i5_t.jpg", "image", "thumb", "2023-11")
	linkFile(t, s, "wxid_friend", 7, "v7t", "v7/v7_thumb.jpg", "video", "thumb", "2023-11")

	text := wechatText(t, wechatHandler(s, root), "get_messages", map[string]any{"chat": "老王"})
	mustContain(t, text, "缩略图："+filepath.Join(root, "i5/i5_t.jpg"), "视频缩略图（视频本身没下载）："+filepath.Join(root, "v7/v7_thumb.jpg"))
	if strings.Contains(text, "原图") {
		t.Fatalf("a thumbnail-only image was called the original:\n%s", text)
	}
	media := wechatText(t, wechatHandler(s, root), "get_message_media", map[string]any{"chat": "老王", "local_id": 5})
	mustContain(t, media, "缩略图："+filepath.Join(root, "i5/i5_t.jpg"))
	if strings.Contains(media, "原图") {
		t.Fatalf("get_message_media called a thumbnail the original:\n%s", media)
	}
}

func TestGetMessagesPagesAfterLocalID(t *testing.T) {
	s := newTestStore(t)
	text := wechatText(t, wechatHandler(s, t.TempDir()), "get_messages", map[string]any{"chat": "老王", "after_local_id": 1})
	if strings.Contains(text, "#1 ") || !strings.Contains(text, "#2 ") {
		t.Fatalf("after_local_id=1 = %q, want only message #2", text)
	}
}

func TestGetMessagesMentionsChatLevelImages(t *testing.T) {
	s := newTestStore(t)
	linkFile(t, s, "", 0, "chat", "ch/chat.dat", "image", "hd", "2023-11")
	if err := s.ReplaceChatMedia([]wechat.ChatMedia{{ChatID: "wxid_friend", SHA256: "chat"}}); err != nil {
		t.Fatal(err)
	}
	text := wechatText(t, wechatHandler(s, t.TempDir()), "get_messages", map[string]any{"chat": "老王"})
	mustContain(t, text, "另有 1 张图片只能确定属于这个会话", "get_chat_media")
}

func TestGetChatMediaListsFilesInOrder(t *testing.T) {
	s := newTestStore(t)
	root := t.TempDir()
	addMessages(t, s, wechat.Message{ChatID: "wxid_friend", LocalID: 3, Sender: "wxid_friend", Kind: "app", Text: "[文件] 报价单.pdf", SentAt: time.Unix(1700000300, 0), MediaHint: &wechat.MediaHint{Kind: "file", FileName: "报价单.pdf"}})
	linkFile(t, s, "wxid_friend", 3, "f3", "f3/f3.pdf", "file", "original", "2023-11")
	linkFile(t, s, "", 0, "chat", "ch/chat.dat", "image", "hd", "2023-11")
	if err := s.ReplaceChatMedia([]wechat.ChatMedia{{ChatID: "wxid_friend", SHA256: "chat"}}); err != nil {
		t.Fatal(err)
	}
	h := wechatHandler(s, root)
	text := wechatText(t, h, "get_chat_media", map[string]any{"chat": "老王"})
	mustContain(t, text, "#3 文件 报价单.pdf："+filepath.Join(root, "f3/f3.pdf"), "[2023-11] 高清图（只能确定属于这个会话）：微信加密格式")
	files := wechatText(t, h, "get_chat_media", map[string]any{"chat": "老王", "kind": "file"})
	if strings.Contains(files, "高清图") {
		t.Fatalf("kind=file listed an image:\n%s", files)
	}
}

func TestSearchMessagesNamesTheChat(t *testing.T) {
	text := wechatText(t, wechatHandler(newTestStore(t), t.TempDir()), "search_messages", map[string]any{"keyword": "报价"})
	mustContain(t, text, "老王 #1 明天的报价 8500")
}

func TestGetMessageMediaListsEveryVersion(t *testing.T) {
	s := newTestStore(t)
	root := t.TempDir()
	addMessages(t, s, wechat.Message{ChatID: "wxid_friend", LocalID: 6, Kind: "video", Text: "[视频]", SentAt: time.Unix(1700000600, 0), MediaHint: &wechat.MediaHint{Kind: "video"}})
	linkFile(t, s, "wxid_friend", 6, "v6", "v6/v6.mp4", "video", "original", "2023-11")
	linkFile(t, s, "wxid_friend", 6, "t6", "t6/t6.jpg", "video", "thumb", "2023-11")
	text := wechatText(t, wechatHandler(s, root), "get_message_media", map[string]any{"chat": "老王", "local_id": 6})
	mustContain(t, text, "视频："+filepath.Join(root, "v6/v6.mp4"), "视频缩略图："+filepath.Join(root, "t6/t6.jpg"), "文件名键")
}

func TestGetMessagesShowsTextReadFromImages(t *testing.T) {
	s := newTestStore(t)
	addMessages(t, s, wechat.Message{ChatID: "wxid_friend", LocalID: 8, Sender: "wxid_friend", Kind: "image", Text: "[图片]", SentAt: time.Unix(1700000800, 0), MediaHint: &wechat.MediaHint{Kind: "image"}})
	linkFile(t, s, "wxid_friend", 8, "o8", "o8/o8.jpg", "image", "original", "2023-11")
	if err := s.SaveOCR("o8", "合同编号 2026\n报价单", []wechat.Label{{ID: "document", Confidence: 0.9}}); err != nil {
		t.Fatal(err)
	}
	h := wechatHandler(s, t.TempDir())
	mustContain(t, wechatText(t, h, "get_messages", map[string]any{"chat": "老王"}), "    图中文字：合同编号 2026 / 报价单")
	mustContain(t, wechatText(t, h, "get_message_media", map[string]any{"chat": "老王", "local_id": 8}),
		"图中文字：合同编号 2026\n报价单", "识别标签：document")
}

func TestGetMessagesShortensLongImageText(t *testing.T) {
	s := newTestStore(t)
	addMessages(t, s, wechat.Message{ChatID: "wxid_friend", LocalID: 8, Kind: "image", Text: "[图片]", SentAt: time.Unix(1700000800, 0), MediaHint: &wechat.MediaHint{Kind: "image"}})
	linkFile(t, s, "wxid_friend", 8, "o8", "o8/o8.jpg", "image", "original", "2023-11")
	if err := s.SaveOCR("o8", strings.Repeat("字", 300), nil); err != nil {
		t.Fatal(err)
	}
	text := wechatText(t, wechatHandler(s, t.TempDir()), "get_messages", map[string]any{"chat": "老王"})
	mustContain(t, text, "图中文字："+strings.Repeat("字", 200)+"…（全文用 get_message_media 查看）")
}

// A keyword that only appears inside an image still finds its message.
func TestSearchMessagesFindsTextInImages(t *testing.T) {
	s := newTestStore(t)
	addMessages(t, s, wechat.Message{ChatID: "wxid_friend", LocalID: 8, Sender: "wxid_friend", Kind: "image", Text: "[图片]", SentAt: time.Unix(1700000800, 0), MediaHint: &wechat.MediaHint{Kind: "image"}})
	linkFile(t, s, "wxid_friend", 8, "o8", "o8/o8.jpg", "image", "original", "2023-11")
	if err := s.SaveOCR("o8", "发票抬头 某某公司", nil); err != nil {
		t.Fatal(err)
	}
	text := wechatText(t, wechatHandler(s, t.TempDir()), "search_messages", map[string]any{"keyword": "发票抬头"})
	mustContain(t, text, "老王 #8 老王: [图片]", "图中文字：发票抬头 某某公司")
}

func TestGetMessagesShowsTextReadFromVideoCovers(t *testing.T) {
	s := newTestStore(t)
	addMessages(t, s, wechat.Message{ChatID: "wxid_friend", LocalID: 9, Kind: "video", Text: "[视频]", SentAt: time.Unix(1700000900, 0), MediaHint: &wechat.MediaHint{Kind: "video"}})
	linkFile(t, s, "wxid_friend", 9, "v9", "v9/v9.mp4", "video", "original", "2023-11")
	linkFile(t, s, "wxid_friend", 9, "c9", "c9/c9.jpg", "video", "cover", "2023-11")
	if err := s.SaveOCR("c9", "产品发布会", nil); err != nil {
		t.Fatal(err)
	}
	h := wechatHandler(s, t.TempDir())
	mustContain(t, wechatText(t, h, "get_messages", map[string]any{"chat": "老王"}), "    封面文字：产品发布会")
	mustContain(t, wechatText(t, h, "search_messages", map[string]any{"keyword": "发布会"}), "#9 [视频]")
}

func voiceMessageWithTranscript(t *testing.T, s *wechat.Store, localID int64, status string, segs []model.TranscriptSegment) {
	t.Helper()
	addMessages(t, s, wechat.Message{ChatID: "wxid_friend", LocalID: localID, Sender: "wxid_friend", Kind: "voice", Text: "[语音]",
		SentAt: time.Unix(1700001000+localID, 0), MediaHint: &wechat.MediaHint{Kind: "voice", DurationMS: 3000}})
	sha := "s" + strconv.FormatInt(localID, 10)
	linkFile(t, s, "wxid_friend", localID, sha, sha+"/"+sha+".silk", "voice", "", "2023-11")
	if err := s.SaveTranscript(sha, status, segs, 3000); err != nil {
		t.Fatal(err)
	}
}

var saidSegments = []model.TranscriptSegment{{StartMs: 0, EndMs: 1500, Text: "明天下午三点开会。"}, {StartMs: 1500, EndMs: 3000, Text: "记得带报价单。"}}

func TestGetMessagesShowsWhatWasSaid(t *testing.T) {
	s := newTestStore(t)
	voiceMessageWithTranscript(t, s, 10, model.TranscriptDone, saidSegments)
	voiceMessageWithTranscript(t, s, 11, model.TranscriptNoSpeech, nil)
	h := wechatHandler(s, t.TempDir())
	mustContain(t, wechatText(t, h, "get_messages", map[string]any{"chat": "老王"}),
		"#10 老王: [语音 3秒]", "语音（SILK 格式）：", "    转写：明天下午三点开会。 / 记得带报价单。", "    转写：（没有说话内容）")
	mustContain(t, wechatText(t, h, "get_message_media", map[string]any{"chat": "老王", "local_id": 10}),
		"[00:00] 明天下午三点开会。", "[00:01] 记得带报价单。")
	mustContain(t, wechatText(t, h, "search_messages", map[string]any{"keyword": "报价单"}), "老王 #10 老王: [语音 3秒]")
}
