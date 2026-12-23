package mcp

import (
	"net/http"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/doctext"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/wikis"
)

func newDocsHandler(t *testing.T) (http.Handler, *database.DB) {
	t.Helper()
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, _ := storage.New(t.TempDir())
	return NewHandler(Deps{Media: Media{DB: db, Store: store}, Secret: testSecret}), db
}

func addDoc(t *testing.T, db *database.DB, d *model.Document, text string) *model.Document {
	t.Helper()
	if d.RelPath == "" {
		d.RelPath = "documents/" + d.Folder + "/" + d.Name
	}
	if err := db.CreateDocument(d); err != nil {
		t.Fatal(err)
	}
	if text != "" {
		if err := db.SetDocumentText(d.ID, text, model.DocTextOK); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func TestDocumentTools(t *testing.T) {
	h, db := newDocsHandler(t)
	// The token's account: what tokenWith signs (testUserID in the other tests).
	owner := "u1" // the account tokenWith signs
	ocr := addDoc(t, db, &model.Document{OwnerUserID: owner, Folder: "项目归档/guji", Name: "古籍OCR_方案对比.docx", Ext: "docx",
		Size: 2048, Source: model.DocSourceProject, SourceRef: "guji:古籍OCR_方案对比.docx"},
		"三种方案对比：PaddleOCR 识别率最高，推荐用于宋人文集。")
	addDoc(t, db, &model.Document{OwnerUserID: owner, Name: "通知.pdf", Ext: "pdf", Size: 100, Source: model.DocSourceWechat,
		SourceRef: "c1@chatroom", SourceName: "经开区群", RelPath: "wechat-media/aa/aa.pdf"}, "关于组织赴泰国曼谷经贸代表团的通知")

	if body := do(t, h, "tools/list", map[string]any{}, withToken(tokenWith(t, mediaPermission))).Body.String(); strings.Contains(body, "search_documents") {
		t.Error("document tools listed without documents.read")
	}
	if rec := do(t, h, "tools/list", map[string]any{}, withToken(tokenWith(t, documentsPermission))); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), "get_document") {
		t.Errorf("documents.read-only token: %d %s", rec.Code, rec.Body.String())
	}

	text, isErr := callText(t, h, "search_documents", map[string]any{"query": "PaddleOCR 宋人"}, documentsPermission)
	if isErr || !strings.Contains(text, "#1 古籍OCR_方案对比.docx") || !strings.Contains(text, "识别率最高") || strings.Contains(text, "通知.pdf") {
		t.Errorf("search = %q", text)
	}
	text, _ = callText(t, h, "search_documents", map[string]any{"query": "曼谷", "source": "wechat"}, documentsPermission)
	if !strings.Contains(text, "微信「经开区群」发来") {
		t.Errorf("wechat search = %q", text)
	}
	text, _ = callText(t, h, "list_documents", map[string]any{}, documentsPermission)
	if !strings.Contains(text, "项目归档/guji（1）") || !strings.Contains(text, "经开区群 [chat=c1@chatroom]（1）") {
		t.Errorf("list = %q", text)
	}
	text, _ = callText(t, h, "get_document", map[string]any{"id": ocr.ID, "offset": 5, "limit": 7}, documentsPermission)
	if !strings.Contains(text, "第 5–12 字") || !strings.Contains(text, "比：Paddl\n") || !strings.Contains(text, "offset=12") ||
		!strings.Contains(text, "项目归档（guji:古籍OCR_方案对比.docx）") {
		t.Errorf("get = %q", text)
	}
	if text, isErr := callText(t, h, "get_document", map[string]any{"id": 99}, documentsPermission); !isErr || !strings.Contains(text, "#99") {
		t.Errorf("missing = %q", text)
	}

	// Off, only names are searched and no text is read.
	doctext.SetEnabled(false)
	t.Cleanup(func() { doctext.SetEnabled(true) })
	if text, _ := callText(t, h, "search_documents", map[string]any{"query": "PaddleOCR"}, documentsPermission); !strings.Contains(text, "没有找到") {
		t.Errorf("off, text hit = %q", text)
	}
	if text, _ := callText(t, h, "search_documents", map[string]any{"query": "古籍"}, documentsPermission); !strings.Contains(text, "#1") {
		t.Errorf("off, name hit = %q", text)
	}
}

func TestWikiCitesDocuments(t *testing.T) {
	h, db := newDocsHandler(t)
	d := addDoc(t, db, &model.Document{OwnerUserID: "u1", Name: "方案.docx", Ext: "docx", Source: model.DocSourceUpload}, "正文")
	_, isErr := callText(t, h, "wiki_write", map[string]any{"slug": "古籍项目", "kind": "project", "body": "用 PaddleOCR。",
		"sources": []any{"doc:1 方案对比", "doc:15"}, "base_rev": 0, "agent": wikiMac}, wikiReadPermission, wikiWritePermission)
	if isErr {
		t.Fatal("write failed")
	}
	text, _ := callText(t, h, "wiki_get", map[string]any{"slug": "古籍项目"}, wikiReadPermission)
	if !strings.Contains(text, "doc:1 方案对比（文档区 #1「方案.docx」") || !strings.Contains(text, "doc:15（文档区里已经没有这份文档）") {
		t.Errorf("wiki_get = %q", text)
	}
	text, _ = callText(t, h, "get_document", map[string]any{"id": d.ID}, documentsPermission)
	if !strings.Contains(text, "引用它的 wiki 页：[[古籍项目]]") {
		t.Errorf("get_document = %q", text)
	}

	wikis.SetEnabled(false)
	t.Cleanup(func() { wikis.SetEnabled(true) })
	if body := do(t, h, "tools/list", map[string]any{}, withToken(tokenWith(t, wikiReadPermission))).Body.String(); strings.Contains(body, "wiki_search") {
		t.Error("wiki tools listed while the plugin is off")
	}
	if text, isErr := callText(t, h, "wiki_list", map[string]any{}, wikiReadPermission); !isErr || !strings.Contains(text, "Wiki 插件没有打开") {
		t.Errorf("off = %q", text)
	}
}
