package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
)

// The wiki for AI tools: pages about the owner's people, trips, places and
// projects, distilled from the raw data the other tools read, so the next
// conversation starts from what an earlier one found. wiki.read searches and
// reads, wiki.write writes and removes; every write is kept.
const (
	wikiReadPermission  = "wiki.read"
	wikiWritePermission = "wiki.write"
)

// wikiRule tells AI tools to read the wiki first and write back what they
// confirmed, with where each fact came from.
const wikiRule = "wiki（wiki_search、wiki_get 等工具）是从这些数据里整理出来的长期记忆，人物、旅行、地点、项目各一页。" +
	"回答关于用户生活和工作的问题时先 wiki_search；从原始数据和文档里查实的、以后还用得上的事实，用 wiki_write 写回对应的页面，" +
	"在 sources 里写明出处：文档区的文档写「doc:编号 说明」（编号是 search_documents 里的 #数字），其他写哪个工具、哪天、哪个会话；页面之间用 [[slug]] 链接。wiki 和原始数据对不上时以原始数据为准，并更正 wiki。"

const wikiAgentArg = "agent 必填：你是谁，写成「主机 · 工具」，例如「Mac mini · Claude Code」，页面历史里会显示是谁改的。"

const wikiKindArg = "kind：person 人物、trip 旅行、place 地点、project 项目、topic 其他主题。"

func wikiReadToolDefs() []toolDef {
	return []toolDef{
		{
			Name:        "wiki_search",
			Description: "在 wiki 里搜页面：query 里的每个词都要出现在页名、标题、正文或出处里（空格分开多个词）。标题命中的在前，然后按最近修改。可选 kind（" + wikiKindArg + "）、limit（默认 10，最多 50）。每条给出 [[slug]]、标题、类型、rev 和命中处的摘要；要看全文用 wiki_get。",
			InputSchema: json.RawMessage(`{"type":"object","required":["query"],"properties":{"query":{"type":"string"},"kind":{"type":"string","enum":["person","trip","place","project","topic"]},"limit":{"type":"integer"}}}`),
		},
		{
			Name:        "wiki_list",
			Description: "列出 wiki 的页面，最近修改的在前。可选 kind（" + wikiKindArg + "）、limit（默认 50，最多 200）。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string","enum":["person","trip","place","project","topic"]},"limit":{"type":"integer"}}}`),
		},
		{
			Name:        "wiki_get",
			Description: "看一页 wiki 的全文、出处、当前 rev，它链接到的页面（还没建的会标出来）和链接到它的页面。slug 必填；可选 rev，看那一次修改后的样子（wiki_history 里有哪些 rev）。改这一页前先用它拿到 rev。",
			InputSchema: json.RawMessage(`{"type":"object","required":["slug"],"properties":{"slug":{"type":"string"},"rev":{"type":"integer"}}}`),
		},
		{
			Name:        "wiki_history",
			Description: "列出一页 wiki 的每一次修改：rev、谁改的、什么时候、正文多长，删除也在里面（页面删了也查得到）。slug 必填。要看某一次的内容用 wiki_get 带 rev；要恢复就把那一版用 wiki_write 写回去。",
			InputSchema: json.RawMessage(`{"type":"object","required":["slug"],"properties":{"slug":{"type":"string"}}}`),
		},
	}
}

func wikiWriteToolDefs() []toolDef {
	return []toolDef{
		{
			Name: "wiki_write",
			Description: "新建或整页改写一页 wiki。slug 必填，页名，例如「何伟」「2026-05 京都」，不能含 [[ ]] | 和换行；body 必填，Markdown 全文，提到别的页面写 [[slug]]；kind 必填（" + wikiKindArg + "）；" +
				"title 可选，默认同 slug；sources 可选，出处列表，每条一句，例如「doc:12 古籍 OCR 方案对比」（文档区 #12）「微信 何伟 2026-05-03」「search_photos 2026-05-01 京都」。" +
				"base_rev 必填：新建写 0；改已有的页面写 wiki_get 拿到的 rev。期间别人改过这一页会被拒绝，这时重新 wiki_get，把两边的内容合起来再写。改写会替换整页，保留原来还对的内容。" + wikiAgentArg,
			InputSchema: json.RawMessage(`{"type":"object","required":["slug","kind","body","base_rev","agent"],"properties":{"slug":{"type":"string"},"title":{"type":"string"},"kind":{"type":"string","enum":["person","trip","place","project","topic"]},"body":{"type":"string"},"sources":{"type":"array","items":{"type":"string"}},"base_rev":{"type":"integer"},"agent":{"type":"string"}}}`),
		},
		{
			Name:        "wiki_delete",
			Description: "删除一页 wiki（最后的内容留在 wiki_history 里，可以写回来）。slug、base_rev（wiki_get 拿到的 rev）必填。只删重复的、写错的页面；合并两页时先把内容写进留下的那页再删。" + wikiAgentArg,
			InputSchema: json.RawMessage(`{"type":"object","required":["slug","base_rev","agent"],"properties":{"slug":{"type":"string"},"base_rev":{"type":"integer"},"agent":{"type":"string"}}}`),
		},
	}
}

func isWikiReadTool(name string) bool {
	switch name {
	case "wiki_search", "wiki_list", "wiki_get", "wiki_history":
		return true
	}
	return false
}

func isWikiWriteTool(name string) bool {
	return name == "wiki_write" || name == "wiki_delete"
}

// Limits on what one write may hold.
const (
	maxWikiSlug       = 80
	maxWikiTitle      = 100
	maxWikiBody       = 20000
	maxWikiSources    = 50
	maxWikiSourceText = 300
)

var wikiKindNames = map[string]string{
	model.WikiPerson: "人物", model.WikiTrip: "旅行", model.WikiPlace: "地点",
	model.WikiProject: "项目", model.WikiTopic: "主题",
}

// wikiSlug tidies a page name: runs of spaces become one. msg says why it
// cannot be a page name.
func wikiSlug(s string) (slug, msg string) {
	slug = strings.Join(strings.Fields(s), " ")
	switch {
	case slug == "":
		return "", "slug 必填"
	case len([]rune(slug)) > maxWikiSlug:
		return "", fmt.Sprintf("slug 太长（最多 %d 字）", maxWikiSlug)
	case strings.Contains(slug, "[[") || strings.Contains(slug, "]]") || strings.Contains(slug, "|"):
		return "", "slug 不能含 [[ ]] 或 |"
	}
	return slug, ""
}

// wikiLinkRe finds [[slug]] and [[slug|text]].
var wikiLinkRe = regexp.MustCompile(`\[\[([^\[\]|\n]+)(?:\|[^\[\]\n]*)?\]\]`)

// wikiLinks returns the pages body links to, each once, in order.
func wikiLinks(body string) []string {
	var out []string
	for _, m := range wikiLinkRe.FindAllStringSubmatch(body, -1) {
		if slug, msg := wikiSlug(m[1]); msg == "" && !slices.Contains(out, slug) {
			out = append(out, slug)
		}
	}
	return out
}

// callWikiTool runs a wiki tool on owner's pages.
func callWikiTool(db *database.DB, owner string, loc *time.Location, name string, args map[string]any) (string, bool, error) {
	switch name {
	case "wiki_search":
		return toolWikiSearch(db, owner, loc, args)
	case "wiki_list":
		return toolWikiList(db, owner, loc, args)
	}
	slug, msg := wikiSlug(argStr(args, "slug"))
	if msg != "" {
		return msg, true, nil
	}
	switch name {
	case "wiki_get":
		return toolWikiGet(db, owner, loc, slug, argInt(args, "rev", 0))
	case "wiki_history":
		return toolWikiHistory(db, owner, loc, slug)
	}

	agent := argStr(args, "agent")
	if agent == "" {
		return "agent 必填：写成「主机 · 工具」，例如「Mac mini · Claude Code」", true, nil
	}
	if _, ok := args["base_rev"]; !ok {
		return "base_rev 必填：新建写 0，改已有的页面写 wiki_get 拿到的 rev", true, nil
	}
	baseRev := argInt(args, "base_rev", -1)
	if name == "wiki_delete" {
		p, err := db.DeleteWikiPage(owner, slug, agent, baseRev)
		switch {
		case errors.Is(err, database.ErrWikiNotFound):
			return fmt.Sprintf("没有「%s」这一页", slug), true, nil
		case errors.Is(err, database.ErrWikiConflict):
			return fmt.Sprintf("「%s」现在是 rev %d（%s 改的），不是你给的 %d：先 wiki_get 看一下再决定删不删", slug, p.Rev, p.UpdatedBy, baseRev), true, nil
		case err != nil:
			return "", false, err
		}
		return fmt.Sprintf("已删除「%s」（最后是 rev %d，内容留在 wiki_history 里）", slug, p.Rev), false, nil
	}
	return toolWikiWrite(db, owner, slug, agent, baseRev, args)
}

func toolWikiWrite(db *database.DB, owner, slug, agent string, baseRev int, args map[string]any) (string, bool, error) {
	kind := argStr(args, "kind")
	if _, ok := wikiKindNames[kind]; !ok {
		return "kind 必填，" + wikiKindArg, true, nil
	}
	title := strings.Join(strings.Fields(argStr(args, "title")), " ")
	if title == "" {
		title = slug
	}
	if len([]rune(title)) > maxWikiTitle {
		return fmt.Sprintf("title 太长（最多 %d 字）", maxWikiTitle), true, nil
	}
	body, _ := args["body"].(string)
	body = strings.TrimSpace(body)
	if body == "" {
		return "body 必填：这一页的 Markdown 全文", true, nil
	}
	if n := len([]rune(body)); n > maxWikiBody {
		return fmt.Sprintf("body 太长（%d 字，最多 %d 字）：拆成几页，用 [[slug]] 互相链接", n, maxWikiBody), true, nil
	}
	sources := []string{}
	for _, s := range argStrings(args, "sources") {
		s = strings.Join(strings.Fields(s), " ")
		if s == "" || slices.Contains(sources, s) {
			continue
		}
		if len([]rune(s)) > maxWikiSourceText {
			return fmt.Sprintf("每条 sources 最多 %d 字", maxWikiSourceText), true, nil
		}
		sources = append(sources, s)
	}
	if len(sources) > maxWikiSources {
		return fmt.Sprintf("sources 最多 %d 条", maxWikiSources), true, nil
	}

	p, err := db.WriteWikiPage(&model.WikiPage{Slug: slug, Title: title, Kind: kind, Body: body, Sources: sources}, owner, agent, baseRev)
	if errors.Is(err, database.ErrWikiConflict) {
		if p == nil {
			return fmt.Sprintf("还没有「%s」这一页（可能被删了，wiki_history 里看得到）：新建写 base_rev 0", slug), true, nil
		}
		return fmt.Sprintf("「%s」已经是 rev %d（%s 在 %s 改的），不是你给的 %d：重新 wiki_get，把两边的内容合起来，再用 base_rev %d 写",
			slug, p.Rev, p.UpdatedBy, p.UpdatedAt.Format(time.RFC3339), baseRev, p.Rev), true, nil
	}
	if err != nil {
		return "", false, err
	}
	verb := "已更新"
	if baseRev == 0 {
		verb = "已新建"
	}
	text := fmt.Sprintf("%s [[%s]]，现在是 rev %d。", verb, p.Slug, p.Rev)
	if missing := missingWikiLinks(db, owner, p.Body); len(missing) > 0 {
		text += "\n链接到的这些页面还没有：" + strings.Join(missing, "、")
	}
	return text, false, nil
}

// missingWikiLinks returns, as [[slug]], the pages body links to that owner
// does not have.
func missingWikiLinks(db *database.DB, owner, body string) []string {
	var out []string
	for _, slug := range wikiLinks(body) {
		if _, err := db.GetWikiPage(owner, slug); errors.Is(err, database.ErrWikiNotFound) {
			out = append(out, "[["+slug+"]]")
		}
	}
	return out
}

func wikiKindFilter(args map[string]any) (string, string) {
	kind := argStr(args, "kind")
	if _, ok := wikiKindNames[kind]; kind != "" && !ok {
		return "", wikiKindArg
	}
	return kind, ""
}

func wikiLine(p *model.WikiPage, loc *time.Location) string {
	title := ""
	if p.Title != p.Slug {
		title = " " + p.Title
	}
	return fmt.Sprintf("· [[%s]]%s（%s，rev %d，%s %s 改）", p.Slug, title, wikiKindNames[p.Kind], p.Rev,
		p.UpdatedAt.In(loc).Format("2006-01-02 15:04"), p.UpdatedBy)
}

func toolWikiList(db *database.DB, owner string, loc *time.Location, args map[string]any) (string, bool, error) {
	kind, msg := wikiKindFilter(args)
	if msg != "" {
		return msg, true, nil
	}
	pages, err := db.ListWikiPages(database.WikiFilter{Owner: owner, Kind: kind, Limit: min(max(argInt(args, "limit", 50), 1), 200)})
	if err != nil {
		return "", false, err
	}
	if len(pages) == 0 {
		return "wiki 里还没有页面。从原始数据里查实了值得记下的事，用 wiki_write 建第一页。", false, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "wiki 共列出 %d 页，最近修改的在前：\n", len(pages))
	for _, p := range pages {
		b.WriteString(wikiLine(p, loc) + "\n")
	}
	return strings.TrimRight(b.String(), "\n"), false, nil
}

func toolWikiSearch(db *database.DB, owner string, loc *time.Location, args map[string]any) (string, bool, error) {
	query := strings.TrimSpace(argStr(args, "query"))
	if query == "" {
		return "query 必填", true, nil
	}
	kind, msg := wikiKindFilter(args)
	if msg != "" {
		return msg, true, nil
	}
	limit := min(max(argInt(args, "limit", 10), 1), 50)
	// Filter the kind after the search, so a kind with few pages still fills.
	pages, err := db.SearchWikiPages(owner, query, 0)
	if err != nil {
		return "", false, err
	}
	var b strings.Builder
	n := 0
	for _, p := range pages {
		if kind != "" && p.Kind != kind {
			continue
		}
		if n == limit {
			break
		}
		n++
		b.WriteString(wikiLine(p, loc) + "\n")
		if s := wikiSnippet(p.Body, strings.Fields(query)); s != "" {
			b.WriteString("  " + s + "\n")
		}
	}
	if n == 0 {
		return fmt.Sprintf("wiki 里没有含「%s」的页面。去原始数据里查（search_timeline 等），查实了用 wiki_write 记下来。", query), false, nil
	}
	return fmt.Sprintf("wiki 里含「%s」的页面 %d 个：\n%s", query, n, strings.TrimRight(b.String(), "\n")), false, nil
}

// wikiSnippet is the 60 or so runes of body around the first word found, on
// one line; "" when no word is in the body.
func wikiSnippet(body string, words []string) string {
	runes := []rune(body)
	lower := []rune(strings.ToLower(body))
	if len(lower) != len(runes) { // lowercasing changed the length: match as written
		lower = runes
	}
	at := -1
	for _, w := range words {
		if i := runeIndex(lower, []rune(strings.ToLower(w))); i >= 0 {
			at = i
			break
		}
	}
	if at < 0 {
		return ""
	}
	const around = 30
	from, to := max(at-around, 0), min(at+around, len(runes))
	s := strings.Join(strings.Fields(string(runes[from:to])), " ")
	if from > 0 {
		s = "…" + s
	}
	if to < len(runes) {
		s += "…"
	}
	return s
}

func runeIndex(s, sub []rune) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if slices.Equal(s[i:i+len(sub)], sub) {
			return i
		}
	}
	return -1
}

func toolWikiGet(db *database.DB, owner string, loc *time.Location, slug string, rev int) (string, bool, error) {
	if rev > 0 {
		revs, err := db.WikiRevisions(owner, slug)
		if err != nil {
			return "", false, err
		}
		for _, r := range revs {
			if r.Rev == rev {
				return wikiRevisionText(slug, r, loc), false, nil
			}
		}
		return fmt.Sprintf("「%s」没有 rev %d，用 wiki_history 看有哪些", slug, rev), true, nil
	}
	p, err := db.GetWikiPage(owner, slug)
	if errors.Is(err, database.ErrWikiNotFound) {
		return fmt.Sprintf("没有「%s」这一页。用 wiki_search 找相近的页名；要新建用 wiki_write，base_rev 写 0。", slug), true, nil
	}
	if err != nil {
		return "", false, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\nslug：%s · %s · rev %d · %s %s 改\n\n%s\n", p.Title, p.Slug, wikiKindNames[p.Kind], p.Rev,
		p.UpdatedAt.In(loc).Format("2006-01-02 15:04"), p.UpdatedBy, p.Body)
	if len(p.Sources) > 0 {
		b.WriteString("\n出处：\n")
		for _, s := range p.Sources {
			b.WriteString("- " + wikiSourceLabel(db, owner, s) + "\n")
		}
	}
	if links := wikiLinks(p.Body); len(links) > 0 {
		missing := missingWikiLinks(db, owner, p.Body)
		var parts []string
		for _, l := range links {
			part := "[[" + l + "]]"
			if slices.Contains(missing, part) {
				part += "（还没有）"
			}
			parts = append(parts, part)
		}
		b.WriteString("\n链接到：" + strings.Join(parts, "、") + "\n")
	}
	back, err := db.WikiBacklinks(owner, p.Slug)
	if err != nil {
		return "", false, err
	}
	if len(back) > 0 {
		var parts []string
		for _, q := range back {
			parts = append(parts, "[["+q.Slug+"]]")
		}
		b.WriteString("被这些页面链接：" + strings.Join(parts, "、") + "\n")
	}
	fmt.Fprintf(&b, "\n要改这一页：wiki_write，base_rev %d。", p.Rev)
	return b.String(), false, nil
}

func wikiRevisionText(slug string, r model.WikiRevision, loc *time.Location) string {
	what := "修改后"
	if r.Deleted {
		what = "删除前"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s（rev %d，%s %s %s的样子）\nslug：%s · %s\n\n%s\n", r.Title, r.Rev,
		r.CreatedAt.In(loc).Format("2006-01-02 15:04"), r.Author, what, slug, wikiKindNames[r.Kind], r.Body)
	if len(r.Sources) > 0 {
		b.WriteString("\n出处：\n")
		for _, s := range r.Sources {
			b.WriteString("- " + s + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func toolWikiHistory(db *database.DB, owner string, loc *time.Location, slug string) (string, bool, error) {
	revs, err := db.WikiRevisions(owner, slug)
	if err != nil {
		return "", false, err
	}
	if len(revs) == 0 {
		return fmt.Sprintf("「%s」没有修改记录", slug), true, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "「%s」的修改记录，最新的在前：\n", slug)
	for _, r := range revs {
		what := fmt.Sprintf("正文 %d 字", len([]rune(r.Body)))
		if r.Deleted {
			what = "删除了这一页"
		}
		fmt.Fprintf(&b, "· rev %d · %s · %s · %s\n", r.Rev, r.CreatedAt.In(loc).Format("2006-01-02 15:04"), r.Author, what)
	}
	return strings.TrimRight(b.String(), "\n"), false, nil
}

// wikiSourceLabel is a source as wiki_get shows it: one citing a 文档区
// document gets the document's current name, or a note that it is gone.
func wikiSourceLabel(db *database.DB, owner, source string) string {
	id := database.WikiSourceDocID(source)
	if id == 0 {
		return source
	}
	d, err := db.GetDocument(owner, id)
	if err != nil || d.DeletedAt != nil {
		return source + "（文档区里已经没有这份文档）"
	}
	return source + "（文档区 #" + strconv.FormatInt(id, 10) + "「" + d.Name + "」，get_document 读全文）"
}
