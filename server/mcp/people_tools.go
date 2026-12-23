package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// People is what the people tools need (implemented by *faces.Service).
// Every method takes the token's account; another account is refused with
// faces.ErrOtherAccount. Hidden people never come back from any of them.
type People interface {
	ListPeople(owner string, includeUnnamed bool) ([]faces.PersonSummary, error)
	PersonCard(owner, key string, recent int) (faces.PersonCard, error)
	Resolve(owner, query string) (faces.Resolution, error)
	PhotosWith(owner string, keys []string) (map[string]bool, error)
	NamesIn(owner string, photoIDs []string) (map[string][]string, error)
	Rename(owner, key, name string) (faces.WriteResult, error)
	SetAliases(owner, key string, aliases []string) (faces.WriteResult, error)
	Link(owner, key string, l faces.LinkRef) (faces.WriteResult, error)
	Unlink(owner, key string, l faces.LinkRef) (faces.WriteResult, error)
	Progress() faces.Status
}

var _ People = (*faces.Service)(nil)

func peopleReadToolDefs() []toolDef {
	return []toolDef{
		{
			Name:        "list_people",
			Description: "列出照片里认出并起了名字的人物：名字、称呼、照片数、第一次和最近一次出现的日期与地点、对上的联系人。默认只列已起名的；include_unnamed 为 true 时也列出常出现但还没起名的人（以“未命名 #编号”指代，附一张代表照片的预览路径）；limit 默认 50，最多 200。时间按常用时区（桌面端设置里的时区，结果第一行写明）显示。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"include_unnamed":{"type":"boolean"},"limit":{"type":"integer"}}}`),
		},
		{
			Name:        "get_person",
			Description: "查看一个人物：每年照片数、第一次和最近一次出现的时间地点与当天照片数、最近一次与“我”的合照、常出现的地点、常一起出现的人、最近几张照片（预览路径）、对上的联系人；对上了微信的人另有每年私聊条数、最近一次和最多的一个月（需要 wechat.read）。person 必填：名字、称呼、“我”或“未命名 #编号”；名字有歧义时返回候选，不会猜。recent 为最近照片张数，默认 5，最多 20。“上次见面”看最近一次出现和最近一次与我的合照。时间按常用时区（桌面端设置里的时区，结果第一行写明）显示。",
			InputSchema: json.RawMessage(`{"type":"object","required":["person"],"properties":{"person":{"type":"string"},"recent":{"type":"integer"}}}`),
		},
	}
}

func peopleWriteToolDefs() []toolDef {
	return []toolDef{
		{
			Name:        "rename_person",
			Description: "给人物起名或改名。person 必填：现在的名字、称呼、“我”或“未命名 #编号”；name 必填，最多 40 个字。合并、移出、拆分只能在桌面端“人物”页面做。",
			InputSchema: json.RawMessage(`{"type":"object","required":["person","name"],"properties":{"person":{"type":"string"},"name":{"type":"string"}}}`),
		},
		{
			Name:        "set_person_aliases",
			Description: "设置人物的称呼（如 妈妈、老妈），替换原有称呼；aliases 为空数组时清除。最多 8 个，每个最多 20 个字。person 必填。",
			InputSchema: json.RawMessage(`{"type":"object","required":["person","aliases"],"properties":{"person":{"type":"string"},"aliases":{"type":"array","items":{"type":"string"}}}}`),
		},
		{
			Name:        "link_person",
			Description: "把人物对上手机通讯录或微信里的联系人，remove 为 true 时取消对上。只在用户在对话里明确说出对应关系时调用（如“妈妈就是微信里备注老妈的那个”）；不要根据名字相像、聊天内容或照片自己判断后调用。person 必填；contact 必填：search_contacts 给出的 id（如 ct12，需要 contacts.read），或微信的 wxid、备注、昵称（需要 wechat.read；备注或昵称要和联系人的完全一样，同名的不止一个时不会写入）。一个微信联系人只能对上一个人。",
			InputSchema: json.RawMessage(`{"type":"object","required":["person","contact"],"properties":{"person":{"type":"string"},"contact":{"type":"string"},"remove":{"type":"boolean"}}}`),
		},
	}
}

func isPeopleReadTool(name string) bool {
	return name == "list_people" || name == "get_person"
}

func isPeopleWriteTool(name string) bool {
	switch name {
	case "rename_person", "set_person_aliases", "link_person":
		return true
	}
	return false
}

// callPeopleTool answers a people tool for owner (the token's account). wc
// is the WeChat store (nil while WeChat is off): get_person's private-chat
// lines and link_person's 备注/昵称 read it. loc is the home zone its dates
// and times are in; perms decide whether linked contacts are named.
func callPeopleTool(p People, wc *wechat.Store, owner string, loc *time.Location, perms map[string]bool, name string, args map[string]any) (string, bool, error) {
	switch name {
	case "list_people":
		return toolListPeople(p, owner, loc, perms, args)
	case "get_person":
		return toolGetPerson(p, wc, owner, loc, perms, args)
	case "rename_person":
		return toolRenamePerson(p, owner, args)
	case "set_person_aliases":
		return toolSetPersonAliases(p, owner, args)
	default:
		return toolLinkPerson(p, wc, owner, perms, args)
	}
}

// driveGoneText stands in for a preview path while the data drive is
// unplugged, as the photo tools say it.
const driveGoneText = "文件暂时不可用（移动硬盘未连接）"

// ctContactID is a phone contact id as search_contacts gives it.
var ctContactID = regexp.MustCompile(`^ct(\d+)$`)

// peopleResult turns a people service error into a tool reply: a refusal is
// tool text the AI can react to (the other account's with a full stop), and
// anything else is a fault that propagates as a JSON-RPC error.
func peopleResult(err error) (string, bool, error) {
	if errors.Is(err, faces.ErrOtherAccount) {
		return err.Error() + "。", true, nil
	}
	if faces.IsRefusal(err) {
		return err.Error(), true, nil
	}
	return "", false, err
}

// peopleDriveGone reports whether the service says the data drive is
// unplugged. It says so only while the switch is on (Status.Waiting is nil
// with it off), so previewText also looks at the path itself.
func peopleDriveGone(p People) bool {
	return slices.Contains(p.Progress().Waiting, "移动硬盘未连接")
}

// previewText is a preview path as the people tools print it, or
// driveGoneText when it cannot be opened now: the service says the drive is
// gone (gone), or the path's folder (the data dir's thumbnails/preview) is
// missing, which is how an unplugged drive shows while the switch is off and
// reads keep working (D12).
func previewText(path string, gone bool) string {
	if gone {
		return driveGoneText
	}
	if info, err := os.Stat(filepath.Dir(path)); err != nil || !info.IsDir() {
		return driveGoneText
	}
	return path
}

func isMeWord(q string) bool {
	switch strings.ToLower(strings.TrimSpace(q)) {
	case "我", "自己", "本人", "me":
		return true
	}
	return false
}

func notFoundText(query string) string {
	return `找不到人物 "` + query + `"。可以先用 list_people 查看已起名的人物（include_unnamed 为 true 时也列出未起名的）。`
}

// resolvePerson turns what the user calls a person (a name, a 称呼, 我 or
// 未命名 #n) into its key and label. msg != "" is the tool's answer instead
// (isErr): not found, ambiguous, no "me" yet, or a refusal. err is a fault.
// Resolve answers rule 1 with no "me" person as an empty Resolution, and a
// hidden "me" as faces.ErrNotFound.
func resolvePerson(p People, owner, query string) (key, label, msg string, err error) {
	r, err := p.Resolve(owner, query)
	switch {
	case errors.Is(err, faces.ErrNotFound):
		return "", "", notFoundText(query), nil
	case err != nil:
		msg, _, err = peopleResult(err)
		return "", "", msg, err
	case r.Key != "":
		return r.Key, r.Label, "", nil
	case len(r.Candidates) > 0:
		var b strings.Builder
		fmt.Fprintf(&b, "\"%s\" 对应多个人物，请说明是哪一个（可以用名字或“未命名 #编号”）：\n", query)
		for i, c := range r.Candidates {
			if i == 10 {
				break
			}
			fmt.Fprintf(&b, "- %s  照片 %d 张\n", personHeader(c), c.Photos)
		}
		return "", "", b.String(), nil
	case isMeWord(query):
		return "", "", "还没有设定哪个人物是你：请在桌面端“人物”页面回答“这是你吗？”，或在人物详情里点“设为我”。", nil
	default:
		return "", "", notFoundText(query), nil
	}
}

// unnamedSummary reports an identity with no name, 称呼 or "me": an unnamed
// group, or an unnamed person.
func unnamedSummary(s faces.PersonSummary) bool {
	return s.Name == "" && !s.IsMe && len(s.Aliases) == 0
}

// personHeader names a person as list_people, get_person and the candidate
// lists do: 名字, 名字（我）, 我, or 未命名 #n, then its 称呼.
func personHeader(s faces.PersonSummary) string {
	h := s.Label()
	if s.Name != "" && s.IsMe {
		h += "（我）"
	}
	if len(s.Aliases) > 0 {
		h += "（称呼：" + strings.Join(s.Aliases, "、") + "）"
	}
	return h
}

func photoRefDate(r faces.PhotoRef, loc *time.Location) string {
	return r.At.In(loc).Format("2006-01-02")
}

func photoRefTime(r faces.PhotoRef, loc *time.Location) string {
	return r.At.In(loc).Format("2006-01-02 15:04")
}

// placeSuffix is " <place>", or "" when the place is unknown.
func placeSuffix(place string) string {
	if place == "" {
		return ""
	}
	return " " + place
}

// linkText is one linked contact, named only when the token may read that
// kind of contact; "" for a kind the tools do not know. The "me" person's
// own WeChat account, linked by the node, reads the same for every token.
func linkText(l faces.LinkInfo, perms map[string]bool) string {
	if l.Auto {
		return "微信：本人账号（自动）"
	}
	name := l.Name
	if name == "" {
		name = "（名字未知）"
	}
	switch l.Kind {
	case personal.LinkPhoneContact:
		if !perms[contactsPermission] {
			return "通讯录：已对上（查看需要 contacts.read）"
		}
		return "通讯录：" + name + "（ct" + l.Ref + "）"
	case personal.LinkWechat:
		if !perms[permission] {
			return "微信：已对上（查看需要 wechat.read）"
		}
		return "微信：" + name + "（" + l.Ref + "）"
	}
	return ""
}

// linkLines is one line per linked contact (each ending in a newline), ""
// when there are none.
func linkLines(links []faces.LinkInfo, perms map[string]bool) string {
	var b strings.Builder
	for _, l := range links {
		if t := linkText(l, perms); t != "" {
			b.WriteString(t + "\n")
		}
	}
	return b.String()
}

func toolListPeople(p People, owner string, loc *time.Location, perms map[string]bool, args map[string]any) (string, bool, error) {
	unnamed := argBool(args, "include_unnamed")
	limit := clampLimit(argInt(args, "limit", 0), 50, 200)
	list, err := p.ListPeople(owner, unnamed)
	if err != nil {
		return peopleResult(err)
	}
	if len(list) == 0 {
		st := p.Progress()
		switch {
		case !st.Enabled:
			return homeZoneLine(loc) + "人物识别已关闭（桌面端 设置 → AI 助手 → 人物识别）。", false, nil
		case !st.Clustered:
			return homeZoneLine(loc) + fmt.Sprintf("人物识别正在进行（已处理 %d/%d 张），还没有归类出人物，请稍后再试。", st.Done, st.Total), false, nil
		case unnamed:
			return homeZoneLine(loc) + "还没有起名的人物，也还没有常出现的人。", false, nil
		default:
			return homeZoneLine(loc) + "还没有起名的人物。在桌面端“人物”页面给常出现的人起名后就能查到；include_unnamed 为 true 时可以先看看常出现但还没起名的人。", false, nil
		}
	}
	gone := peopleDriveGone(p)
	var b strings.Builder
	b.WriteString(homeZoneLine(loc))
	for i, s := range list {
		if i == limit {
			fmt.Fprintf(&b, "（还有 %d 个，提高 limit 查看，最多 200）\n", len(list)-limit)
			break
		}
		fmt.Fprintf(&b, "%s  照片 %d 张\n", personHeader(s), s.Photos)
		if s.Photos == 0 {
			b.WriteString("    还没有照片\n")
		} else {
			fmt.Fprintf(&b, "    第一次：%s%s   最近：%s%s\n",
				photoRefDate(s.First, loc), placeSuffix(s.First.City), photoRefDate(s.Last, loc), placeSuffix(s.Last.City))
		}
		var parts []string
		for _, l := range s.Links {
			if t := linkText(l, perms); t != "" {
				parts = append(parts, t)
			}
		}
		if len(parts) > 0 {
			b.WriteString("    " + strings.Join(parts, "   ") + "\n")
		}
		if unnamedSummary(s) && s.Cover.Preview != "" {
			fmt.Fprintf(&b, "    代表照片：%s\n", previewText(s.Cover.Preview, gone))
		}
	}
	return b.String(), false, nil
}

func toolGetPerson(p People, wc *wechat.Store, owner string, loc *time.Location, perms map[string]bool, args map[string]any) (string, bool, error) {
	query := argStr(args, "person")
	if query == "" {
		return "person 必填。", true, nil
	}
	key, _, msg, err := resolvePerson(p, owner, query)
	if err != nil || msg != "" {
		return msg, msg != "", err
	}
	c, err := p.PersonCard(owner, key, clampLimit(argInt(args, "recent", 0), 5, 20))
	if errors.Is(err, faces.ErrNotFound) {
		return notFoundText(query), true, nil
	}
	if err != nil {
		return peopleResult(err)
	}
	var b strings.Builder
	b.WriteString(homeZoneLine(loc))
	header := personHeader(c.PersonSummary)
	if unnamedSummary(c.PersonSummary) {
		header += "（还没起名）"
	}
	b.WriteString(header + "\n")
	if c.Photos == 0 {
		b.WriteString("照片：0 张（照片已删除）\n")
	} else {
		years := make([]string, 0, len(c.Years))
		for _, y := range c.Years {
			years = append(years, fmt.Sprintf("%d 年 %d 张", y.Year, y.Count))
		}
		fmt.Fprintf(&b, "照片：%d 张（%s）\n", c.Photos, strings.Join(years, "、"))
		fmt.Fprintf(&b, "第一次出现：%s%s（当天 %d 张）\n", photoRefTime(c.First, loc), placeSuffix(c.First.Spot), c.First.SameDay)
		fmt.Fprintf(&b, "最近一次出现：%s%s（当天 %d 张）\n", photoRefTime(c.Last, loc), placeSuffix(c.Last.Spot), c.Last.SameDay)
	}
	if c.HasMe && !c.IsMe {
		if w := c.LastWithMe; w != nil {
			fmt.Fprintf(&b, "最近一次与我的合照：%s%s（当天 %d 张）\n", photoRefTime(*w, loc), placeSuffix(w.Spot), w.SameDay)
		} else {
			b.WriteString("最近一次与我的合照：没有\n")
		}
	}
	if len(c.Places) > 0 {
		parts := make([]string, 0, len(c.Places))
		for _, pl := range c.Places {
			parts = append(parts, fmt.Sprintf("%s（%d 张）", pl.Label, pl.Count))
		}
		fmt.Fprintf(&b, "常出现的地点：%s\n", strings.Join(parts, "、"))
	}
	if len(c.Together) > 0 {
		parts := make([]string, 0, len(c.Together))
		for _, t := range c.Together {
			parts = append(parts, fmt.Sprintf("%s（%d 张）", t.Label, t.Count))
		}
		fmt.Fprintf(&b, "常一起出现：%s\n", strings.Join(parts, "、"))
	}
	b.WriteString(linkLines(c.Links, perms))
	chats, err := privateChatLines(wc, c, loc, perms)
	if err != nil {
		return "", false, err
	}
	b.WriteString(chats)
	if c.Photos > 0 && len(c.Recent) > 0 {
		gone := peopleDriveGone(p)
		b.WriteString("最近的照片：\n")
		for _, r := range c.Recent {
			fmt.Fprintf(&b, "    [%s] %s %s", photoRefTime(r, loc), photoKindLabel(r.Kind), r.ID)
			if r.Spot != "" {
				fmt.Fprintf(&b, "  %s", r.Spot)
			}
			b.WriteString("\n")
			fmt.Fprintf(&b, "        预览：%s\n", previewText(r.Preview, gone))
		}
	}
	return b.String(), false, nil
}

func toolRenamePerson(p People, owner string, args map[string]any) (string, bool, error) {
	query, name := argStr(args, "person"), argStr(args, "name")
	if query == "" {
		return "person 必填。", true, nil
	}
	if name == "" {
		return "name 必填。", true, nil
	}
	key, label, msg, err := resolvePerson(p, owner, query)
	if err != nil || msg != "" {
		return msg, msg != "", err
	}
	if _, err := p.Rename(owner, key, name); err != nil {
		return peopleResult(err)
	}
	return fmt.Sprintf("已改名：%s → %s。", label, name), false, nil
}

func toolSetPersonAliases(p People, owner string, args map[string]any) (string, bool, error) {
	query := argStr(args, "person")
	if query == "" {
		return "person 必填。", true, nil
	}
	if _, ok := args["aliases"].([]any); !ok {
		return "aliases 必填。", true, nil
	}
	aliases := argStrings(args, "aliases")
	key, label, msg, err := resolvePerson(p, owner, query)
	if err != nil || msg != "" {
		return msg, msg != "", err
	}
	if _, err := p.SetAliases(owner, key, aliases); err != nil {
		return peopleResult(err)
	}
	var shown []string
	for _, a := range aliases {
		if !slices.ContainsFunc(shown, func(s string) bool { return strings.EqualFold(s, a) }) {
			shown = append(shown, a)
		}
	}
	if len(shown) == 0 {
		return fmt.Sprintf("已清除 %s 的称呼。", label), false, nil
	}
	return fmt.Sprintf("已设置 %s 的称呼：%s。", label, strings.Join(shown, "、")), false, nil
}

// privateChatLines is get_person's 微信私聊 line for each WeChat contact c is
// linked to by hand (contract §8.10), each ending in a newline: only with
// wechat.read and a WeChat store, never for "我" (whose own account is
// linked by the node). Counts, years and months are in loc.
func privateChatLines(wc *wechat.Store, c faces.PersonCard, loc *time.Location, perms map[string]bool) (string, error) {
	if wc == nil || !perms[permission] || c.IsMe {
		return "", nil
	}
	var linked []faces.LinkInfo
	for _, l := range c.Links {
		if l.Kind == personal.LinkWechat && !l.Auto {
			linked = append(linked, l)
		}
	}
	if len(linked) == 0 {
		return "", nil
	}
	_, self, err := wc.Self()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, l := range linked {
		name := l.Name
		if name == "" {
			name = l.Ref
		}
		y, err := wc.ChatYearly(l.Ref, loc, self)
		if err != nil {
			return "", err
		}
		if y.Total == 0 {
			fmt.Fprintf(&b, "微信私聊（%s）：还没有消息\n", name)
			continue
		}
		var mine *int
		if self != "" {
			mine = &y.Mine
		}
		years := make([]string, 0, len(y.Years))
		for _, yc := range y.Years {
			years = append(years, fmt.Sprintf("%d 年 %s", yc.Year, num(yc.Count)))
		}
		fmt.Fprintf(&b, "微信私聊（%s）：共 %s 条，你发 %s；%s；最近一次 %s；最多的一个月 %s（%s 条）\n",
			name, num(y.Total), mineText(mine), strings.Join(years, " · "), y.LastAt.In(loc).Format("2006-01-02 15:04"),
			y.TopMonth, num(y.TopMonthCount))
	}
	return b.String(), nil
}

// wechatLinkRef is the wxid link_person's contact names (contract §8.10):
// with remove, first a WeChat contact the person is linked to by hand, as
// given (its contacts row may be gone); then the node's own account (Link
// and Unlink refuse it in their own words); a contact's wxid; the one
// person contact whose remark or nick is exactly contact. msg != "" answers
// instead (isError; nothing is written): several such contacts, only ones
// that contain it, or none. err is a fault.
func wechatLinkRef(p People, wc *wechat.Store, owner, key, contact string, remove bool) (ref, msg string, err error) {
	if remove {
		card, err := p.PersonCard(owner, key, 0)
		if err != nil {
			text, _, fault := peopleResult(err)
			return "", text, fault
		}
		for _, l := range card.Links {
			if l.Kind == personal.LinkWechat && !l.Auto && l.Ref == contact {
				return contact, "", nil
			}
		}
	}
	_, self, err := wc.Self()
	if err != nil {
		return "", "", err
	}
	if self != "" && contact == self {
		return contact, "", nil
	}
	c, ok, err := wc.ContactByID(contact)
	if err != nil {
		return "", "", err
	}
	if ok {
		return c.WxID, "", nil
	}
	exact, err := wc.ExactPersonContacts(contact)
	if err != nil {
		return "", "", err
	}
	switch {
	case len(exact) == 1:
		return exact[0].WxID, "", nil
	case len(exact) > 1:
		return "", `备注或昵称是 "` + contact + `" 的微信联系人不止一个：` + "\n" + linkCandidateLines(exact) + "请确认是哪一个，再用 wxid 写入。", nil
	}
	some, err := wc.PersonContacts(contact, 10)
	if err != nil {
		return "", "", err
	}
	if len(some) > 0 {
		return "", `没有备注或昵称正好是 "` + contact + `" 的微信联系人，包含它的有：` + "\n" + linkCandidateLines(some) + "请确认是哪一个，再用 wxid 写入。", nil
	}
	return "", `找不到微信联系人 "` + contact + `"。可以先用 get_contact 查 wxid。`, nil
}

// linkCandidateLines is "- <remark, else nick, else wxid>（<wxid>）\n" per contact.
func linkCandidateLines(cs []wechat.Contact) string {
	var b strings.Builder
	for _, c := range cs {
		name := c.Remark
		if name == "" {
			name = c.Nick
		}
		if name == "" {
			name = c.WxID
		}
		fmt.Fprintf(&b, "- %s（%s）\n", name, c.WxID)
	}
	return b.String()
}

// toolLinkPerson checks the contact permission before it resolves or
// validates anything, so a token that cannot read contacts learns nothing
// about them. A WeChat contact is resolved through wechatLinkRef while
// WeChat runs; without a store it goes to the service as given, which
// refuses it. The contact's name is the write's Label (Link and Unlink set
// it to the contact's name); without one, the text after the last " ↔ " of
// its summary (contract §9.4: "… ↔ <contact name>").
func toolLinkPerson(p People, wc *wechat.Store, owner string, perms map[string]bool, args map[string]any) (string, bool, error) {
	contact := argStr(args, "contact")
	if contact == "" {
		return "contact 必填。", true, nil
	}
	l := faces.LinkRef{Kind: personal.LinkWechat, Ref: contact}
	if m := ctContactID.FindStringSubmatch(contact); m != nil {
		l = faces.LinkRef{Kind: personal.LinkPhoneContact, Ref: m[1]}
		if !perms[contactsPermission] {
			return "令牌缺少 contacts.read，请在桌面端重新复制 MCP 配置", true, nil
		}
	} else if !perms[permission] {
		return "令牌缺少 wechat.read，请在桌面端重新复制 MCP 配置", true, nil
	}
	query := argStr(args, "person")
	if query == "" {
		return "person 必填。", true, nil
	}
	key, label, msg, err := resolvePerson(p, owner, query)
	if err != nil || msg != "" {
		return msg, msg != "", err
	}
	remove := argBool(args, "remove")
	if l.Kind == personal.LinkWechat && wc != nil {
		ref, msg, err := wechatLinkRef(p, wc, owner, key, contact, remove)
		if err != nil || msg != "" {
			return msg, msg != "", err
		}
		l.Ref = ref
	}
	write := p.Link
	if remove {
		write = p.Unlink
	}
	res, err := write(owner, key, l)
	if err != nil {
		return peopleResult(err)
	}
	name := res.Label
	if i := strings.LastIndex(res.Summary, " ↔ "); name == "" && i >= 0 {
		name = res.Summary[i+len(" ↔ "):]
	}
	if name == "" {
		name = "（名字未知）"
	}
	switch {
	case remove:
		return fmt.Sprintf("已取消 %s 与 %s 的对应。", label, name), false, nil
	case l.Kind == personal.LinkPhoneContact:
		return fmt.Sprintf("已把 %s 对上通讯录联系人 %s（ct%s）。", label, name, l.Ref), false, nil
	default:
		return fmt.Sprintf("已把 %s 对上微信联系人 %s（%s）。", label, name, l.Ref), false, nil
	}
}
