package mcp

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// maxMessages caps one get_messages call; after_local_id pages past it.
const maxMessages = 500

// toolDef describes one MCP tool for tools/list.
type toolDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

func toolDefs() []toolDef {
	return []toolDef{
		{
			Name: "list_chats",
			Description: "列出微信会话。可选 query 按会话名或群名模糊匹配，limit 限制数量（默认 50）。最后活跃时间按常用时区（桌面端设置里的时区，结果第一行写明）显示。" +
				"可选 from/to（" + rangeArgs + "）和 sort（recent 按最后活跃，默认；messages 按这段时间的条数）：给了 from/to 或 sort=messages 时，每行写这段时间的条数、你发的条数、有消息的天数和最后一条的时间。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"limit":{"type":"integer"},"from":{"type":"string"},"to":{"type":"string"},"sort":{"type":"string","enum":["recent","messages"]}}}`),
		},
		{
			Name: "search_messages",
			Description: "全文搜索微信消息，结果带会话名和消息 #编号。keyword 必填；可选 chat 限定会话、from/to 限定时间范围（" + rangeArgs + "）、limit（默认 50）。消息时间和 from/to 按常用时区（桌面端设置里的时区，结果第一行写明）算。" +
				"可选 sender 只看某人发的：“我”、wxid、人物的名字或称呼（需要 people.read，用他对上的微信号）、微信备注或昵称。",
			InputSchema: json.RawMessage(`{"type":"object","required":["keyword"],"properties":{"keyword":{"type":"string"},"chat":{"type":"string"},"sender":{"type":"string"},"from":{"type":"string"},"to":{"type":"string"},"limit":{"type":"integer"}}}`),
		},
		{
			Name: "get_messages",
			Description: "按会话取消息，按时间正序，每次最多 500 条。chat 必填（会话名或 wxid）；可选 from/to（" + rangeArgs + "），" +
				"after_local_id 用于翻页（传上一页最后一条消息的 #编号）。每条消息带 #编号和发言人（\"我\"或对方的备注/昵称）；" +
				"图片、视频、文件消息下一行给出本机文件路径，可以直接打开查看，打不开时说明原因。消息时间和 from/to 按常用时区（桌面端设置里的时区，结果第一行写明）算。" + replyDraftRule,
			InputSchema: json.RawMessage(`{"type":"object","required":["chat"],"properties":{"chat":{"type":"string"},"from":{"type":"string"},"to":{"type":"string"},"after_local_id":{"type":"integer"}}}`),
		},
		{
			Name:        "get_contact",
			Description: "按备注、昵称或 wxid 查找联系人。name 必填。",
			InputSchema: json.RawMessage(`{"type":"object","required":["name"],"properties":{"name":{"type":"string"}}}`),
		},
		{
			Name:        "get_message_media",
			Description: "列出一条微信消息关联的全部本机文件版本（原图/高清/缩略图、视频/封面等）及其路径和匹配方式。chat 和 local_id（消息的 #编号）必填。",
			InputSchema: json.RawMessage(`{"type":"object","required":["chat","local_id"],"properties":{"chat":{"type":"string"},"local_id":{"type":"integer"}}}`),
		},
		{
			Name: "get_chat_media",
			Description: "按时间列出一个会话的图片、视频、文件及本机路径，包括对不上具体消息、只能确定属于该会话的图片。" +
				"chat 必填；可选 kind（image/video/file）、from/to（" + rangeArgs + "）、limit（默认 100，最多 500）。时间和 from/to 按常用时区（桌面端设置里的时区，结果第一行写明）算。",
			InputSchema: json.RawMessage(`{"type":"object","required":["chat"],"properties":{"chat":{"type":"string"},"kind":{"type":"string","enum":["image","video","file"]},"from":{"type":"string"},"to":{"type":"string"},"limit":{"type":"integer"}}}`),
		},
	}
}

// callTool dispatches a tools/call and returns display text. A user-facing
// problem (bad argument, ambiguous chat) is returned as text with isErr=true;
// only an internal failure returns a non-nil error. pc lets search_messages
// read sender= as a person (with people.read).
func callTool(v wechatView, pc peopleCtx, name string, args map[string]any) (text string, isErr bool, err error) {
	switch name {
	case "list_chats":
		return toolListChats(v, args)
	case "search_messages":
		return toolSearchMessages(v, pc, args)
	case "get_messages":
		return toolGetMessages(v, args)
	case "get_contact":
		return toolGetContact(v.store, args)
	case "get_message_media":
		return toolGetMessageMedia(v, args)
	case "get_chat_media":
		return toolGetChatMedia(v, args)
	default:
		return fmt.Sprintf("未知工具: %s", name), true, nil
	}
}

func toolGetMessageMedia(v wechatView, args map[string]any) (string, bool, error) {
	name := argStr(args, "chat")
	localID := int64(argInt(args, "local_id", 0))
	if name == "" || localID <= 0 {
		return "chat 和 local_id 必填。", true, nil
	}
	chatID, msg, err := resolveOneChat(v.store, name)
	if err != nil || chatID == "" {
		return msg, chatID == "" && err == nil, err
	}
	links, err := v.store.MessageMedia(chatID, localID)
	if err != nil {
		return "", false, err
	}
	if len(links) == 0 {
		hint, hasHint, err := v.store.MessageHint(chatID, localID)
		if err != nil {
			return "", false, err
		}
		if line := v.mediaLine(wechat.Message{}, hint, hasHint); line != "" {
			return line + "。", false, nil
		}
		return "这条消息没有图片、视频或文件。", false, nil
	}
	best, _ := wechat.BestLink(links)
	ordered := []wechat.MediaLink{best}
	for _, link := range links {
		if link.SHA256 != best.SHA256 {
			ordered = append(ordered, link)
		}
	}
	var b strings.Builder
	for _, link := range ordered {
		fmt.Fprintf(&b, "%s（匹配方式：%s）\n", v.fileLine(link, ""), methodLabel(link.MatchMethod))
		text, labels, read, err := v.store.ImageText(link.SHA256)
		if err != nil {
			return "", false, err
		}
		if !read {
			continue
		}
		if text != "" {
			fmt.Fprintf(&b, "  图中文字：%s\n", text)
		}
		if len(labels) > 0 {
			ids := make([]string, 0, len(labels))
			for _, l := range labels {
				ids = append(ids, l.ID)
			}
			fmt.Fprintf(&b, "  识别标签：%s\n", strings.Join(ids, ", "))
		}
	}
	for _, link := range ordered {
		if !isHeard(link) {
			continue
		}
		tr, ok, err := v.store.Transcript(link.SHA256)
		if err != nil {
			return "", false, err
		}
		if !ok {
			continue
		}
		if len(tr.Segments) == 0 {
			b.WriteString("转写：（没有说话内容）\n")
			continue
		}
		b.WriteString("转写：\n")
		for i, seg := range tr.Segments {
			if i == maxSegmentsPerCall {
				fmt.Fprintf(&b, "（共 %d 段，只列出前 %d 段）\n", len(tr.Segments), maxSegmentsPerCall)
				break
			}
			b.WriteString(timedLine(seg) + "\n")
		}
	}
	return b.String(), false, nil
}

func toolGetChatMedia(v wechatView, args map[string]any) (string, bool, error) {
	name := argStr(args, "chat")
	if name == "" {
		return "chat 不能为空。", true, nil
	}
	kind := argStr(args, "kind")
	if kind != "" && kind != "image" && kind != "video" && kind != "file" {
		return "kind 只能是 image、video 或 file。", true, nil
	}
	chatID, msg, err := resolveOneChat(v.store, name)
	if err != nil || chatID == "" {
		return msg, chatID == "" && err == nil, err
	}
	from, to, msg := parseRange(argStr(args, "from"), argStr(args, "to"), v.loc)
	if msg != "" {
		return msg, true, nil
	}
	limit := argInt(args, "limit", 100)
	if limit <= 0 || limit > maxMessages {
		limit = maxMessages
	}
	items, err := v.store.ChatMediaItems(chatID, kind, from, to, limit, v.loc)
	if err != nil {
		return "", false, err
	}
	if len(items) == 0 {
		return homeZoneLine(v.loc) + "这个会话在该时间范围内没有已备份的图片、视频或文件。", false, nil
	}
	var b strings.Builder
	b.WriteString(homeZoneLine(v.loc))
	for _, it := range items {
		link := wechat.MediaLink{Kind: it.Kind, Variant: it.Variant, RelPath: it.RelPath}
		if it.LocalID == 0 {
			fmt.Fprintf(&b, "[%s] %s\n", it.Month, v.fileLine(link, "只能确定属于这个会话"))
			continue
		}
		line := v.fileLine(link, videoNote(link))
		if it.Kind == "file" && it.FileName != "" {
			line = "文件 " + it.FileName + "：" + v.location(it.RelPath)
		}
		fmt.Fprintf(&b, "[%s] #%d %s\n", it.SentAt.In(v.loc).Format("2006-01-02 15:04"), it.LocalID, line)
	}
	return b.String(), false, nil
}

// listChatsSortBad answers a sort other than recent or messages.
const listChatsSortBad = "sort 只能是 recent 或 messages"

// toolListChats lists the chats by their last message, as it always has; with
// from/to or sort=messages it counts each chat's messages in the range
// instead (listChatsVolumes).
func toolListChats(v wechatView, args map[string]any) (string, bool, error) {
	fromRaw, toRaw, sortBy := argStr(args, "from"), argStr(args, "to"), argStr(args, "sort")
	if sortBy != "" && sortBy != "recent" && sortBy != "messages" {
		return listChatsSortBad, true, nil
	}
	if fromRaw != "" || toRaw != "" || sortBy == "messages" {
		return listChatsVolumes(v, fromRaw, toRaw, argStr(args, "query"), sortBy == "messages", argInt(args, "limit", 50))
	}
	chats, err := v.store.ListChats(argStr(args, "query"), argInt(args, "limit", 50))
	if err != nil {
		return "", false, err
	}
	if len(chats) == 0 {
		return homeZoneLine(v.loc) + "没有匹配的会话。", false, nil
	}
	var b strings.Builder
	b.WriteString(homeZoneLine(v.loc))
	for _, c := range chats {
		fmt.Fprintf(&b, "%s（%s）最后活跃 %s\n", c.DisplayName, c.ID, c.LastAt.In(v.loc).Format("2006-01-02 15:04"))
	}
	return b.String(), false, nil
}

// listChatsVolumes is list_chats with from/to or sort=messages (contract
// §8.10): each chat's messages in the range, counted from wechat.db itself
// (Store.ChatVolumes), so it works before the timeline is built and lists
// chats without a chats row by their id. query keeps the chats whose id or
// name contains it (letters in any case) before limit, as without the range
// (contract §2 item 20). byMessages orders by the count, else by the last
// message (sort=recent, the default). limit is as without the range.
func listChatsVolumes(v wechatView, fromRaw, toRaw, query string, byMessages bool, limit int) (string, bool, error) {
	from, to, msg := parseRange(fromRaw, toRaw, v.loc)
	if msg != "" {
		return msg, true, nil
	}
	_, self, err := v.store.Self()
	if err != nil {
		return "", false, err
	}
	vols, err := v.store.ChatVolumes(from, to, self, v.loc)
	if err != nil {
		return "", false, err
	}
	if len(vols) == 0 {
		return homeZoneLine(v.loc) + "这段时间没有消息。", false, nil
	}
	if query != "" {
		q := strings.ToLower(query)
		kept := vols[:0]
		for _, c := range vols {
			if strings.Contains(strings.ToLower(c.ChatID), q) || strings.Contains(strings.ToLower(c.Name), q) {
				kept = append(kept, c)
			}
		}
		vols = kept
		if len(vols) == 0 {
			return homeZoneLine(v.loc) + "这段时间没有匹配的会话。", false, nil
		}
	}
	order := "条数"
	if !byMessages {
		order = "最后活跃"
		sort.SliceStable(vols, func(i, j int) bool {
			if !vols[i].LastAt.Equal(vols[j].LastAt) {
				return vols[i].LastAt.After(vols[j].LastAt)
			}
			return vols[i].ChatID < vols[j].ChatID
		})
	}
	if limit <= 0 {
		limit = 50
	}
	if len(vols) > limit {
		vols = vols[:limit]
	}
	var b strings.Builder
	b.WriteString(homeZoneLine(v.loc))
	fmt.Fprintf(&b, "%s，按%s排：\n", listChatsSpan(from, to, v.loc), order)
	for _, c := range vols {
		mine := "—" // wechat.db does not know the self wxid yet
		if self != "" {
			mine = num(c.Mine)
		}
		fmt.Fprintf(&b, "%s（%s）%s：%s 条，你发 %s，%d 天有消息，最后 %s\n", c.Name, c.ChatID, listChatsKind(c.ChatID),
			num(c.Total), mine, c.Days, c.LastAt.In(v.loc).Format("2006-01-02 15:04"))
	}
	return b.String(), false, nil
}

// listChatsSpan names list_chats' range: both days, "<from>～今天",
// "最早～<to>", or 全部时间.
func listChatsSpan(from, to time.Time, loc *time.Location) string {
	day := func(t time.Time) string { return t.In(loc).Format("2006-01-02") }
	switch {
	case from.IsZero() && to.IsZero():
		return "全部时间"
	case to.IsZero():
		return day(from) + "～今天"
	case from.IsZero():
		return "最早～" + day(to)
	}
	return day(from) + "～" + day(to)
}

// listChatsKind is 私聊, 群聊, 发给自己 (文件传输助手) or 其他 (official
// accounts and system chats), by wechat.ChatKindOf.
func listChatsKind(chatID string) string {
	kind, counted := wechat.ChatKindOf(chatID)
	switch {
	case !counted:
		return "其他"
	case kind == wechat.ChatGroup:
		return "群聊"
	case kind == wechat.ChatSelf:
		return "发给自己"
	}
	return "私聊"
}

func toolSearchMessages(v wechatView, pc peopleCtx, args map[string]any) (string, bool, error) {
	kw := argStr(args, "keyword")
	if kw == "" {
		return "keyword 不能为空。", true, nil
	}
	from, to, msg := parseRange(argStr(args, "from"), argStr(args, "to"), v.loc)
	if msg != "" {
		return msg, true, nil
	}
	senders, msg, err := searchSender(v.store, pc, argStr(args, "sender"))
	if err != nil || msg != "" {
		return msg, msg != "", err
	}
	limit := argInt(args, "limit", 50)
	o := wechat.SearchOptions{Keyword: kw, Chat: argStr(args, "chat"), Senders: senders, From: from, To: to, Limit: limit}
	msgs, err := v.store.SearchWith(o)
	if err != nil {
		return "", false, err
	}
	inImages, err := v.store.SearchMediaTextWith(o)
	if err != nil {
		return "", false, err
	}
	msgs = mergeNewestFirst(msgs, inImages, limit)
	if len(msgs) == 0 {
		return homeZoneLine(v.loc) + "没有匹配的消息。", false, nil
	}
	text, err := v.formatMessages(msgs, true)
	if err != nil {
		return "", false, err
	}
	return homeZoneLine(v.loc) + text, false, nil
}

// senderMeUnknown answers sender=我 before the self wxid is known (contract §2 item 9).
const senderMeUnknown = "还不知道你本人的微信号（微信同步还没读到你发的消息），sender=我 暂时不能用"

// searchSender turns search_messages' sender into the sender ids to keep
// (nil: any sender), taking the first reading that applies (contract
// §8.10): 我; a wxid known as a contact or as a sender; with people.read, a
// person's linked WeChat ids; a WeChat remark or nickname. msg != "" is the
// tool's answer instead (isErr).
func searchSender(store *wechat.Store, pc peopleCtx, raw string) (senders []string, msg string, err error) {
	if raw == "" {
		return nil, "", nil
	}
	if isMeWord(raw) {
		return searchSenderSelf(store)
	}
	_, known, err := store.ContactByID(raw)
	if err == nil && !known {
		known, err = store.HasSender(raw)
	}
	if err != nil {
		return nil, "", err
	}
	if known {
		return []string{raw}, "", nil
	}
	if pc.svc != nil && pc.read {
		ids, msg, found, err := searchSenderPerson(store, pc, raw)
		if err != nil || found {
			return ids, msg, err
		}
	}
	return searchSenderContact(store, raw)
}

// searchSenderSelf is the self wxid wechat.db recorded (Store.Self).
func searchSenderSelf(store *wechat.Store) ([]string, string, error) {
	_, wxid, err := store.Self()
	if err != nil {
		return nil, "", err
	}
	if wxid == "" {
		return nil, senderMeUnknown, nil
	}
	return []string{wxid}, "", nil
}

// searchSenderPerson reads raw as a person: their linked WeChat ids, the
// self wxid for the "me" person, or the candidates when several match.
// found is false when raw names no person (any refusal of the people
// service, faces.ErrNotFound among them): the caller goes on to contacts.
func searchSenderPerson(store *wechat.Store, pc peopleCtx, raw string) (ids []string, msg string, found bool, err error) {
	r, err := pc.svc.Resolve(pc.owner, raw)
	switch {
	case faces.IsRefusal(err):
		return nil, "", false, nil
	case err != nil:
		return nil, "", true, err
	case len(r.Candidates) > 0:
		_, _, msg, err = resolvePerson(pc.svc, pc.owner, raw)
		return nil, msg, true, err
	case r.Key == "":
		return nil, "", false, nil
	}
	card, err := pc.svc.PersonCard(pc.owner, r.Key, 1)
	switch {
	case faces.IsRefusal(err):
		return nil, "", false, nil
	case err != nil:
		return nil, "", true, err
	case card.IsMe:
		ids, msg, err = searchSenderSelf(store)
		return ids, msg, true, err
	}
	for _, l := range card.Links {
		if l.Kind == personal.LinkWechat && !slices.Contains(ids, l.Ref) {
			ids = append(ids, l.Ref)
		}
	}
	if len(ids) == 0 {
		return nil, r.Label + "还没有对上微信联系人，可以直接给 wxid 或微信备注", true, nil
	}
	return ids, "", true, nil
}

// searchSenderContact reads raw as a WeChat remark or nickname, matched as
// get_contact matches it, groups left out.
func searchSenderContact(store *wechat.Store, raw string) ([]string, string, error) {
	found, err := store.FindContact(raw)
	if err != nil {
		return nil, "", err
	}
	var people []wechat.Contact
	for _, c := range found {
		if !c.IsGroup {
			people = append(people, c)
		}
	}
	switch len(people) {
	case 0:
		return nil, `找不到发言人 "` + raw + `"。可以写 我、wxid、人物的名字或称呼、微信备注或昵称。`, nil
	case 1:
		return []string{people[0].WxID}, "", nil
	}
	sort.Slice(people, func(i, j int) bool { return people[i].WxID < people[j].WxID })
	var b strings.Builder
	fmt.Fprintf(&b, "\"%s\" 对应多个微信联系人，请用 wxid：\n", raw)
	for i, c := range people {
		if i == 10 {
			break
		}
		fmt.Fprintf(&b, "- %s（%s）\n", orID(orID(c.Remark, c.Nick), c.WxID), c.WxID)
	}
	return nil, b.String(), nil
}

// mergeNewestFirst joins two newest-first result lists without repeating a
// message, keeping at most limit.
func mergeNewestFirst(a, b []wechat.Message, limit int) []wechat.Message {
	seen := map[string]bool{}
	var out []wechat.Message
	for _, m := range append(append([]wechat.Message{}, a...), b...) {
		key := m.ChatID + "\x00" + strconv.FormatInt(m.LocalID, 10)
		if !seen[key] {
			seen[key] = true
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SentAt.After(out[j].SentAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func toolGetMessages(v wechatView, args map[string]any) (string, bool, error) {
	name := argStr(args, "chat")
	if name == "" {
		return "chat 不能为空。", true, nil
	}
	chatID, msg, err := resolveOneChat(v.store, name)
	if err != nil || chatID == "" {
		return msg, chatID == "" && err == nil, err
	}
	from, to, msg := parseRange(argStr(args, "from"), argStr(args, "to"), v.loc)
	if msg != "" {
		return msg, true, nil
	}
	msgs, err := v.store.Messages(chatID, from, to, maxMessages, int64(argInt(args, "after_local_id", 0)))
	if err != nil {
		return "", false, err
	}
	if len(msgs) == 0 {
		return homeZoneLine(v.loc) + "该时间范围内没有消息。", false, nil
	}
	text, err := v.formatMessages(msgs, false)
	if err != nil {
		return "", false, err
	}
	var b strings.Builder
	b.WriteString(homeZoneLine(v.loc))
	b.WriteString(text)
	if len(msgs) == maxMessages {
		fmt.Fprintf(&b, "（已达单次上限 %d 条；继续读取请传 after_local_id=%d）\n", maxMessages, msgs[len(msgs)-1].LocalID)
		return b.String(), false, nil
	}
	n, err := v.store.ChatMediaCount(chatID, from, to, v.loc)
	if err != nil {
		return "", false, err
	}
	if n > 0 {
		fmt.Fprintf(&b, "—— 这段时间里另有 %d 张图片只能确定属于这个会话、对不上具体消息，可用 get_chat_media 查看\n", n)
	}
	return b.String(), false, nil
}

func toolGetContact(store *wechat.Store, args map[string]any) (string, bool, error) {
	name := argStr(args, "name")
	if name == "" {
		return "name 不能为空。", true, nil
	}
	cs, err := store.FindContact(name)
	if err != nil {
		return "", false, err
	}
	if len(cs) == 0 {
		return fmt.Sprintf("找不到联系人 %q。", name), false, nil
	}
	var b strings.Builder
	for _, c := range cs {
		kind := "联系人"
		if c.IsGroup {
			kind = "群聊"
		}
		fmt.Fprintf(&b, "%s：备注=%s 昵称=%s wxid=%s\n", kind, c.Remark, c.Nick, c.WxID)
	}
	return b.String(), false, nil
}

// resolveOneChat maps a chat name to a chat_id. When it cannot pick exactly
// one, chatID is empty and msg says why (no match, or the candidates).
func resolveOneChat(store *wechat.Store, name string) (chatID, msg string, err error) {
	chatID, candidates, err := resolveChat(store, name)
	if err != nil || chatID != "" {
		return chatID, "", err
	}
	if len(candidates) == 0 {
		return "", fmt.Sprintf("找不到会话 %q。", name), nil
	}
	var b strings.Builder
	b.WriteString("匹配到多个会话，请用更精确的名称或 wxid：\n")
	for _, c := range candidates {
		fmt.Fprintf(&b, "- %s（%s）\n", c.DisplayName, c.ID)
	}
	return "", b.String(), nil
}

// resolveChat maps a chat name to a single chat_id: an exact chat_id in the
// chats table, else an exact chat_id that has messages, else the one chat
// whose id or name contains it. It returns candidates when the name is
// ambiguous (chatID empty, candidates set).
func resolveChat(store *wechat.Store, name string) (chatID string, candidates []wechat.Chat, err error) {
	chats, err := store.ListChats(name, 20)
	if err != nil {
		return "", nil, err
	}
	for _, c := range chats {
		if c.ID == name {
			return name, nil, nil // exact wxid match wins
		}
	}
	// A chat_id with messages but no chats row (41 such chats hold 7% of the
	// messages on the real node): the timeline lists them by id, so the id
	// must open. Only the exact id, never a part of it.
	ok, err := store.HasChatMessages(name)
	if err != nil {
		return "", nil, err
	}
	if ok {
		return name, nil, nil
	}
	if len(chats) == 1 {
		return chats[0].ID, nil, nil
	}
	return "", chats, nil
}

// homeZoneLine heads a photo, transcript or WeChat answer that carries a
// time: the home zone it is shown in and dates in from/to are read in
// (loc, always server.home() for these tools), so an AI client cannot take
// a capture or message time for local time at the photo's place or the chat
// partner's. Unlike the calendar/contacts tools' zoneLine, these tools
// always show this one fixed zone, so there is no "today" to carry and no
// current time to give — just the zone.
func homeZoneLine(loc *time.Location) string {
	return "时间按 " + loc.String() + "（常用时区）显示\n"
}

// parseTimeIn reads "" (the zero time), a date (its midnight in loc) or an
// RFC 3339 instant. Only parseRange (time_range.go) calls it: every dated
// tool reads from/to through parseRange. loc is the server's home zone
// (server.home) or, for the calendar tools, the phone calendar's
// (DisplayZone); never the Mac's own zone.
func parseTimeIn(s string, loc *time.Location) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, loc); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, s)
}

func argStr(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func argInt(args map[string]any, key string, def int) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return def
}
