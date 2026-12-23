package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/doctext"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/wikis"
)

// The 文档区 for AI tools (rwc 文档区与 LLM Wiki 设计, 2026-12-08): the
// owner's finished documents — uploaded, archived from projects, or received
// in WeChat — searched by name and by the text the 文档检索 plugin read out
// of them.
const documentsPermission = "documents.read"

// documentsRule points AI tools at the 文档区.
const documentsRule = "用户的报告、方案、合同等文档（包括微信里收到的文件）在文档区：用 search_documents 按内容搜、get_document 读全文。"

func documentToolDefs() []toolDef {
	return []toolDef{
		{
			Name: "search_documents",
			Description: "在用户的文档区里搜文档（上传的、从项目归档的、微信里收到的 Word、PDF、Excel、PPT 等）：query 里的每个词（空格分开）都要出现在文件名或正文里，文件名命中的在前，然后按时间从新到旧。" +
				"可选 source（upload 上传、project 项目归档、import 导入、disk 手放进文件夹、wechat 微信）、folder（文件夹，含子文件夹）、chat（微信聊天 id）、ext（扩展名数组，如 [\"pdf\",\"docx\"]）、limit（默认 20，最多 100）。" +
				"每条给出 #编号、文件名、位置或来源、大小、时间和命中处前后的文字；要看全文用 get_document。正文搜索要「文档检索」插件开着，关着时只按文件名搜。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"source":{"type":"string","enum":["upload","project","import","disk","wechat"]},"folder":{"type":"string"},"chat":{"type":"string"},"ext":{"type":"array","items":{"type":"string"}},"limit":{"type":"integer"}}}`),
		},
		{
			Name: "get_document",
			Description: "读一份文档：文件名、位置、所有来源、版本、文字状态，以及读出的正文。id 必填（#编号里的数字）。正文长的分段读：offset（从第几个字开始，默认 0）、limit（读多少字，默认 20000，最多 50000），结尾会说还剩多少、下一段从哪里开始。" +
				"扫描件、图片型 PDF 和不支持的格式没有正文，只给文件信息。",
			InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"integer"},"offset":{"type":"integer"},"limit":{"type":"integer"}}}`),
		},
		{
			Name:        "list_documents",
			Description: "列出文档区的文档，最近的在前，不看正文。可选 folder（只看这个文件夹，含子文件夹）、source（同 search_documents）、chat（微信聊天 id）、limit（默认 50，最多 200）。不带参数时开头还会列出所有文件夹和发来文件最多的微信聊天。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"folder":{"type":"string"},"source":{"type":"string","enum":["upload","project","import","disk","wechat"]},"chat":{"type":"string"},"limit":{"type":"integer"}}}`),
		},
	}
}

func isDocumentTool(name string) bool {
	switch name {
	case "search_documents", "get_document", "list_documents":
		return true
	}
	return false
}

// callDocumentTool runs a 文档区 tool on owner's documents ("" for all).
func callDocumentTool(m Media, owner string, loc *time.Location, name string, args map[string]any) (string, bool, error) {
	switch name {
	case "search_documents":
		f := documentFilter(owner, args, 20, 100)
		f.Query = argStr(args, "query")
		if f.Query == "" {
			return "query 必填", true, nil
		}
		docs, err := m.DB.ListDocuments(f)
		if err != nil {
			return "", false, err
		}
		if !doctext.Enabled() {
			docs = nameHits(docs, f.Query)
		}
		var b strings.Builder
		if len(docs) == 0 {
			b.WriteString("没有找到。")
		}
		for _, d := range docs {
			b.WriteString(documentLine(d, loc))
			if d.Snippet != "" && doctext.Enabled() {
				b.WriteString("\n    …" + d.Snippet + "…")
			}
			b.WriteByte('\n')
		}
		if !doctext.Enabled() {
			b.WriteString("\n（" + doctext.OffMessage + "；现在只按文件名搜。）")
		}
		return strings.TrimSpace(b.String()), false, nil

	case "list_documents":
		f := documentFilter(owner, args, 50, 200)
		docs, err := m.DB.ListDocuments(f)
		if err != nil {
			return "", false, err
		}
		var b strings.Builder
		if f.Folder == "" && f.Source == "" && f.SourceRef == "" {
			if folders, err := m.DB.DocumentFolders(owner); err == nil && len(folders) > 0 {
				b.WriteString("文件夹：")
				for i, fo := range folders {
					if i > 0 {
						b.WriteString("、")
					}
					p := fo.Path
					if p == "" {
						p = "（根目录）"
					}
					fmt.Fprintf(&b, "%s（%d）", p, fo.Count)
				}
				b.WriteString("\n")
			}
			if chats, err := m.DB.DocumentChats(owner); err == nil && len(chats) > 0 {
				b.WriteString("微信里发来文件最多的聊天：")
				for i, c := range chats[:min(len(chats), 10)] {
					if i > 0 {
						b.WriteString("、")
					}
					fmt.Fprintf(&b, "%s [chat=%s]（%d）", c.Name, c.ChatID, c.Count)
				}
				b.WriteString("\n")
			}
			if b.Len() > 0 {
				b.WriteString("\n")
			}
		}
		if len(docs) == 0 {
			b.WriteString("没有文档。")
		}
		for _, d := range docs {
			b.WriteString(documentLine(d, loc) + "\n")
		}
		return strings.TrimSpace(b.String()), false, nil

	case "get_document":
		id := int64(argInt(args, "id", 0))
		if id <= 0 {
			return "id 必填", true, nil
		}
		d, err := m.DB.GetDocument(owner, id)
		if errors.Is(err, database.ErrDocumentNotFound) || (err == nil && d.DeletedAt != nil) {
			return fmt.Sprintf("没有 #%d 这份文档", id), true, nil
		}
		if err != nil {
			return "", false, err
		}
		return documentDetail(m, owner, d, loc, argInt(args, "offset", 0), argInt(args, "limit", 20000))
	}
	return "unknown tool", true, nil
}

func documentFilter(owner string, args map[string]any, def, most int) database.DocumentFilter {
	limit := argInt(args, "limit", def)
	if limit <= 0 || limit > most {
		limit = def
	}
	f := database.DocumentFilter{Owner: owner, Limit: limit, Recursive: true,
		Folder: strings.Trim(argStr(args, "folder"), "/"), Source: argStr(args, "source")}
	if chat := argStr(args, "chat"); chat != "" {
		f.Source, f.SourceRef = model.DocSourceWechat, chat
	}
	for _, e := range argStrings(args, "ext") {
		f.Ext = append(f.Ext, strings.ToLower(strings.TrimPrefix(e, ".")))
	}
	return f
}

// nameHits keeps the documents whose name has every word of query: with the
// text index off, a hit in old text must not count.
func nameHits(docs []*model.Document, query string) []*model.Document {
	var out []*model.Document
	for _, d := range docs {
		ok := true
		for _, w := range strings.Fields(query) {
			if !strings.Contains(strings.ToLower(d.Name), strings.ToLower(w)) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, d)
		}
	}
	return out
}

func documentPlace(d *model.Document) string {
	switch d.Source {
	case model.DocSourceWechat:
		who := d.SourceName
		if who == "" {
			who = d.SourceRef
		}
		return "微信「" + who + "」发来"
	}
	if d.Folder == "" {
		return "文档区根目录"
	}
	return d.Folder + "/"
}

func documentLine(d *model.Document, loc *time.Location) string {
	when := d.UpdatedAt
	if d.SentAt != nil {
		when = *d.SentAt
	}
	return fmt.Sprintf("#%d %s · %s · %s · %s%s", d.ID, d.Name, documentPlace(d), sizeLabel(d.Size),
		when.In(loc).Format("2006-01-02"), textStatusNote(d.TextStatus))
}

func textStatusNote(status string) string {
	switch status {
	case model.DocTextPending:
		return " · 正文还没读"
	case model.DocTextNone:
		return " · 没有文字（扫描件或图片）"
	case model.DocTextUnsupported:
		return " · 格式读不了正文"
	case model.DocTextFailed:
		return " · 正文读取失败"
	case model.DocTextTruncated:
		return " · 正文太长，只读了前面一部分"
	}
	return ""
}

func sizeLabel(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d B", n)
}

var sourceNames = map[string]string{
	model.DocSourceUpload: "上传", model.DocSourceProject: "项目归档", model.DocSourceImport: "导入",
	model.DocSourceDisk: "放进文件夹", model.DocSourceWechat: "微信",
}

func documentDetail(m Media, owner string, d *model.Document, loc *time.Location, offset, limit int) (string, bool, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "#%d %s\n位置：%s\n大小：%s，第 %d 版，最后修改 %s\n", d.ID, d.Name, documentPlace(d), sizeLabel(d.Size),
		d.Rev, d.UpdatedAt.In(loc).Format("2006-01-02 15:04"))
	if d.SentAt != nil {
		fmt.Fprintf(&b, "微信发送时间：%s\n", d.SentAt.In(loc).Format("2006-01-02 15:04"))
	}
	if m.Store != nil {
		if dir := m.Store.DataDir(); dir != "" {
			fmt.Fprintf(&b, "主节点上的文件：%s\n", filepath.Join(dir, filepath.FromSlash(d.RelPath)))
		}
	}
	var srcs []string
	for _, s := range d.Sources {
		label := sourceNames[s.Source]
		if label == "" {
			label = s.Source
		}
		if s.SourceRef != "" && s.Source != model.DocSourceWechat {
			label += "（" + s.SourceRef + "）"
		}
		srcs = append(srcs, label)
	}
	if len(srcs) > 0 {
		b.WriteString("来源：" + strings.Join(srcs, "、") + "\n")
	}
	if vs, err := m.DB.DocumentVersions(d.ID); err == nil && len(vs) > 0 {
		fmt.Fprintf(&b, "旧版本：%d 个\n", len(vs))
	}
	if wikis.Enabled() {
		if pages, err := m.DB.WikiPagesCitingDocument(owner, d.ID); err == nil && len(pages) > 0 {
			var refs []string
			for _, p := range pages {
				refs = append(refs, "[["+p.Slug+"]]")
			}
			b.WriteString("引用它的 wiki 页：" + strings.Join(refs, "、") + "\n")
		}
	}
	if !doctext.Enabled() {
		b.WriteString("\n" + doctext.OffMessage + "，读不了正文。")
		return b.String(), false, nil
	}
	if note := textStatusNote(d.TextStatus); note != "" && d.TextStatus != model.DocTextTruncated {
		b.WriteString("\n" + strings.TrimPrefix(note, " · ") + "。")
		return b.String(), false, nil
	}
	text, err := m.DB.DocumentText(d.ID)
	if err != nil {
		return "", false, err
	}
	if limit <= 0 || limit > 50000 {
		limit = 20000
	}
	total := utf8.RuneCountInString(text)
	if offset < 0 {
		offset = 0
	}
	if offset >= total {
		fmt.Fprintf(&b, "\n正文共 %d 字，offset %d 之后没有了。", total, offset)
		return b.String(), false, nil
	}
	r := []rune(text)
	end := min(offset+limit, total)
	fmt.Fprintf(&b, "\n正文（第 %d–%d 字，共 %d 字）：\n%s", offset, end, total, string(r[offset:end]))
	if end < total {
		fmt.Fprintf(&b, "\n\n（还有 %d 字，用 offset=%d 接着读。）", total-end, end)
	}
	if d.TextStatus == model.DocTextTruncated {
		b.WriteString("\n（原文太长，只读出了前面一部分。）")
	}
	return b.String(), false, nil
}
