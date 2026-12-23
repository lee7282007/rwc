//go:build !lite

package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/doctext"
	"github.com/lee7282007/rwc/server/documents"
	"github.com/lee7282007/rwc/server/model"
)

// Documents is the node's 文档区, set by package main before SetupRouter; nil
// leaves the routes out (tests, the lite build).
var Documents *documents.Store

// DocumentsHandler serves the 文档区 to the desktop app and the phone.
//
//	GET    /api/documents?folder=&recursive=1&source=&chat=&project=&ext=pdf,docx&q=&trash=1&limit=&offset=
//	                                       → {documents, text_enabled}
//	GET    /api/documents/folders          → {folders, chats, text, text_enabled}
//	POST   /api/documents                  multipart file, folder, name? → 201 {document, outcome}
//	GET    /api/documents/:id              → {document, versions, wiki}
//	GET    /api/documents/:id/file?rev=&download=1
//	GET    /api/documents/:id/text?offset=&limit= → {text, total, status}
//	PATCH  /api/documents/:id              {folder?, name?} → document (moved)
//	POST   /api/documents/:id/restore      {rev} → document (that version is current again)
//	DELETE /api/documents/:id              → to the trash (a WeChat file: hidden)
//	POST   /api/documents/:id/undelete     → document
//	POST   /api/documents/archive          {path} → {document, outcome}: a file in a project folder on this node
//	GET    /api/documents/import-candidates → {candidates}: documents in this node's project folders
//
// outcome: created, version (the same folder and name had other content,
// which is now a version), unchanged, duplicate (the same content is already
// a document; it is returned).
type DocumentsHandler struct {
	docs *documents.Store
	db   *database.DB
	cfg  *config.Config
}

func registerDocumentRoutes(api *gin.RouterGroup, docs *documents.Store, db *database.DB, cfg *config.Config) {
	h := &DocumentsHandler{docs: docs, db: db, cfg: cfg}
	api.GET("/documents", h.List)
	api.GET("/documents/folders", h.Folders)
	api.POST("/documents", h.Upload)
	api.POST("/documents/archive", h.Archive)
	api.GET("/documents/import-candidates", h.ImportCandidates)
	api.GET("/documents/project-root", h.ProjectRootReview)
	api.POST("/documents/project-root/remove", h.RemoveRootChat)
	api.POST("/documents/project-root/archive", h.ArchiveRootFile)
	api.GET("/documents/:id", h.Get)
	api.GET("/documents/:id/file", h.File)
	api.GET("/documents/:id/text", h.Text)
	api.PATCH("/documents/:id", h.Move)
	api.POST("/documents/:id/restore", h.Restore)
	api.DELETE("/documents/:id", h.Delete)
	api.POST("/documents/:id/undelete", h.Undelete)
}

func (h *DocumentsHandler) nodeUserID() string {
	if h.cfg == nil {
		return ""
	}
	return h.cfg.UserID
}

func (h *DocumentsHandler) scope(c *gin.Context) string { return ownScope(c, h.nodeUserID()) }

func (h *DocumentsHandler) author(c *gin.Context) string {
	if authUserID(c) == "" || authUserID(c) == h.nodeUserID() {
		return "用户"
	}
	return authUserID(c)
}

func docID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid document id"})
		return 0, false
	}
	return id, true
}

func docError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, database.ErrDocumentNotFound), errors.Is(err, database.ErrDocumentVersionNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "文档不存在"})
	case errors.Is(err, documents.ErrBadName):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
	}
}

func (h *DocumentsHandler) List(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "100"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	offset, _ := strconv.Atoi(c.Query("offset"))
	f := database.DocumentFilter{
		Owner:     h.scope(c),
		Folder:    documents.CleanFolder(c.Query("folder")),
		Recursive: c.Query("recursive") == "1",
		Source:    c.Query("source"),
		Query:     strings.TrimSpace(c.Query("q")),
		Deleted:   c.Query("trash") == "1",
		Limit:     limit,
		Offset:    max(offset, 0),
	}
	if chat := c.Query("chat"); chat != "" {
		f.Source, f.SourceRef = model.DocSourceWechat, chat
	}
	if p := c.Query("project"); p != "" {
		f.SourceRef = p + ":"
	}
	if ext := c.Query("ext"); ext != "" {
		f.Ext = strings.Split(ext, ",")
	}
	docs, err := h.db.ListDocuments(f)
	if err != nil {
		docError(c, err)
		return
	}
	body := gin.H{"documents": docs, "text_enabled": doctext.Enabled()}
	if isLocalApp(c) {
		// The desktop app on this computer opens the folder itself.
		if root, err := h.docs.Abs(documents.DirName); err == nil {
			body["root"] = root
		}
	}
	c.JSON(http.StatusOK, body)
}

func (h *DocumentsHandler) Folders(c *gin.Context) {
	owner := h.scope(c)
	folders, err := h.db.DocumentFolders(owner)
	if err != nil {
		docError(c, err)
		return
	}
	chats, err := h.db.DocumentChats(owner)
	if err != nil {
		docError(c, err)
		return
	}
	counts, err := h.db.DocumentTextCounts(owner)
	if err != nil {
		docError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"folders": folders, "chats": chats, "text": counts, "text_enabled": doctext.Enabled()})
}

func (h *DocumentsHandler) Upload(c *gin.Context) {
	if refuseIfDriveUnusable(c) {
		return
	}
	fh, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少文件（file）"})
		return
	}
	name := c.PostForm("name")
	if name == "" {
		name = fh.Filename
	}
	f, err := fh.Open()
	if err != nil {
		docError(c, err)
		return
	}
	defer f.Close()
	d, outcome, err := h.docs.Put(documents.PutInput{Owner: h.scope(c), Folder: c.PostForm("folder"), Name: name,
		Source: model.DocSourceUpload, Author: h.author(c), Body: f})
	if err != nil {
		docError(c, err)
		return
	}
	status := http.StatusOK
	if outcome == documents.Created {
		status = http.StatusCreated
	}
	c.JSON(status, gin.H{"document": d, "outcome": outcome})
}

func (h *DocumentsHandler) Get(c *gin.Context) {
	id, ok := docID(c)
	if !ok {
		return
	}
	d, err := h.db.GetDocument(h.scope(c), id)
	if err != nil {
		docError(c, err)
		return
	}
	versions, err := h.db.DocumentVersions(id)
	if err != nil {
		docError(c, err)
		return
	}
	body := gin.H{"document": d, "versions": versions, "text_enabled": doctext.Enabled(),
		"wiki": documentWikiRefs(h.db, h.scope(c), id)}
	if isLocalApp(c) {
		// The desktop app on this computer opens and shows the file itself;
		// edited in place, the next scan keeps the old one as a version.
		if abs, err := h.docs.Abs(d.RelPath); err == nil {
			body["path"] = abs
		}
	}
	c.JSON(http.StatusOK, body)
}

func (h *DocumentsHandler) File(c *gin.Context) {
	id, ok := docID(c)
	if !ok {
		return
	}
	if refuseIfDriveUnusable(c) {
		return
	}
	d, err := h.db.GetDocument(h.scope(c), id)
	if err != nil {
		docError(c, err)
		return
	}
	rel, name := d.RelPath, d.Name
	if r := c.Query("rev"); r != "" && r != strconv.Itoa(d.Rev) {
		rev, err := strconv.Atoi(r)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid rev"})
			return
		}
		v, err := h.db.DocumentVersion(id, rev)
		if err != nil {
			docError(c, err)
			return
		}
		rel = v.RelPath
		ext := filepath.Ext(name)
		name = fmt.Sprintf("%s (第%d版)%s", strings.TrimSuffix(name, ext), rev, ext)
	}
	abs, err := h.docs.Abs(rel)
	if err != nil {
		docError(c, err)
		return
	}
	if _, err := os.Stat(abs); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "文件不在了"})
		return
	}
	disp := "inline"
	if c.Query("download") == "1" {
		disp = "attachment"
	}
	c.Header("Content-Disposition", fmt.Sprintf(`%s; filename="%s"; filename*=UTF-8''%s`, disp, asciiName(name), url.PathEscape(name)))
	http.ServeFile(c.Writer, c.Request, abs)
}

// asciiName is name for the old filename= parameter, which some clients
// read alone.
func asciiName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			b.WriteByte('_')
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (h *DocumentsHandler) Text(c *gin.Context) {
	id, ok := docID(c)
	if !ok {
		return
	}
	d, err := h.db.GetDocument(h.scope(c), id)
	if err != nil {
		docError(c, err)
		return
	}
	text, err := h.db.DocumentText(id)
	if err != nil {
		docError(c, err)
		return
	}
	offset, _ := strconv.Atoi(c.Query("offset"))
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20000"))
	part, total := runeSlice(text, offset, limit)
	c.JSON(http.StatusOK, gin.H{"text": part, "total": total, "status": d.TextStatus, "text_enabled": doctext.Enabled()})
}

// runeSlice is text from character offset, at most limit characters, and
// how many characters text has.
func runeSlice(text string, offset, limit int) (string, int) {
	total := utf8.RuneCountInString(text)
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = total
	}
	if offset >= total {
		return "", total
	}
	r := []rune(text)
	end := min(offset+limit, total)
	return string(r[offset:end]), total
}

func (h *DocumentsHandler) Move(c *gin.Context) {
	id, ok := docID(c)
	if !ok {
		return
	}
	var req struct {
		Folder *string `json:"folder"`
		Name   *string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	owner := h.scope(c)
	cur, err := h.db.GetDocument(owner, id)
	if err != nil {
		docError(c, err)
		return
	}
	folder, name := cur.Folder, cur.Name
	if req.Folder != nil {
		folder = *req.Folder
	}
	if req.Name != nil {
		name = *req.Name
	}
	d, err := h.docs.Move(owner, id, folder, name)
	if err != nil {
		if errors.Is(err, database.ErrDocumentNotFound) {
			docError(c, err)
			return
		}
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, d)
}

func (h *DocumentsHandler) Restore(c *gin.Context) {
	id, ok := docID(c)
	if !ok {
		return
	}
	var req struct {
		Rev int `json:"rev"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Rev <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少 rev"})
		return
	}
	d, err := h.docs.RestoreVersion(h.scope(c), id, req.Rev, h.author(c))
	if err != nil {
		docError(c, err)
		return
	}
	c.JSON(http.StatusOK, d)
}

func (h *DocumentsHandler) Delete(c *gin.Context) {
	id, ok := docID(c)
	if !ok {
		return
	}
	if err := h.docs.Delete(h.scope(c), id); err != nil {
		docError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *DocumentsHandler) Undelete(c *gin.Context) {
	id, ok := docID(c)
	if !ok {
		return
	}
	d, err := h.docs.Undelete(h.scope(c), id)
	if err != nil {
		docError(c, err)
		return
	}
	c.JSON(http.StatusOK, d)
}

// projectFile resolves p to a file inside this node's project root, and
// names its project (the first folder under the root) and its path there.
func (h *DocumentsHandler) projectFile(p string) (abs, project, inProject string, err error) {
	root := h.cfg.ProjectRoot()
	if root == "" {
		return "", "", "", errors.New("这台电脑没有项目目录")
	}
	rootReal, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", "", err
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", "", "", err
	}
	rel, err := filepath.Rel(rootReal, real)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", "", "", errors.New("只能归档项目目录里的文件")
	}
	parts := strings.SplitN(filepath.ToSlash(rel), "/", 2)
	if len(parts) < 2 {
		return "", "", "", errors.New("文件要在某个项目的文件夹里")
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", "", "", err
	}
	if !info.Mode().IsRegular() {
		return "", "", "", errors.New("只能归档文件")
	}
	return real, parts[0], parts[1], nil
}

// ArchiveFolder is where a project's archived files go in the 文档区.
func ArchiveFolder(project string) string { return "项目归档/" + project }

func (h *DocumentsHandler) Archive(c *gin.Context) {
	if refuseIfDriveUnusable(c) {
		return
	}
	var req struct {
		Path   string `json:"path"`
		Source string `json:"source"` // "import" from the one-off list; else "project"
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Path == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少 path"})
		return
	}
	abs, project, inProject, err := h.projectFile(req.Path)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	f, err := os.Open(abs)
	if err != nil {
		docError(c, err)
		return
	}
	defer f.Close()
	source := model.DocSourceProject
	if req.Source == model.DocSourceImport {
		source = model.DocSourceImport
	}
	d, outcome, err := h.docs.Put(documents.PutInput{Owner: h.scope(c), Folder: ArchiveFolder(project),
		Name: filepath.Base(abs), Source: source, SourceRef: project + ":" + inProject, Author: h.author(c), Body: f})
	if err != nil {
		docError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"document": d, "outcome": outcome})
}

// importExts are the documents the one-off import offers.
var importExts = map[string]bool{"doc": true, "docx": true, "pdf": true, "xls": true, "xlsx": true,
	"ppt": true, "pptx": true, "rtf": true, "odt": true, "wps": true, "et": true, "dps": true}

// skipDirs are folders of code, builds and caches: never documents.
var skipDirs = map[string]bool{"node_modules": true, "vendor": true, "build": true, "dist": true, "target": true,
	"__pycache__": true, "venv": true, "site-packages": true, "Pods": true, "DerivedData": true, "out": true}

const maxImportCandidates = 3000

// ImportCandidates lists the documents in this node's project folders, so
// the owner can pick what goes into the 文档区. Nothing is moved.
func (h *DocumentsHandler) ImportCandidates(c *gin.Context) {
	root := h.cfg.ProjectRoot()
	rootReal, err := filepath.EvalSymlinks(root)
	if root == "" || err != nil {
		c.JSON(http.StatusOK, gin.H{"candidates": []any{}})
		return
	}
	type candidate struct {
		Path     string `json:"path"`
		Project  string `json:"project"`
		Rel      string `json:"rel"`
		Name     string `json:"name"`
		Size     int64  `json:"size"`
		Modified int64  `json:"modified"`
		Archived bool   `json:"archived"`
	}
	archived := map[string]bool{}
	if docs, err := h.db.ListDocuments(database.DocumentFilter{Owner: h.scope(c), Limit: 100000}); err == nil {
		for _, d := range docs {
			if d.Source == model.DocSourceProject || d.Source == model.DocSourceImport {
				archived[d.SourceRef] = true
			}
		}
	}
	var out []candidate
	truncated := false
	filepath.Walk(rootReal, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		name := info.Name()
		if info.IsDir() {
			if p != rootReal && (strings.HasPrefix(name, ".") || skipDirs[name] || strings.HasSuffix(name, ".app")) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "~$") || !importExts[documents.Ext(name)] {
			return nil
		}
		rel, err := filepath.Rel(rootReal, p)
		if err != nil {
			return nil
		}
		parts := strings.SplitN(filepath.ToSlash(rel), "/", 2)
		if len(parts) < 2 {
			return nil // loose in the root: not in a project
		}
		if len(out) >= maxImportCandidates {
			truncated = true
			return filepath.SkipAll
		}
		out = append(out, candidate{Path: p, Project: parts[0], Rel: parts[1], Name: name, Size: info.Size(),
			Modified: info.ModTime().Unix(), Archived: archived[parts[0]+":"+parts[1]]})
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].Project != out[j].Project {
			return out[i].Project < out[j].Project
		}
		return out[i].Rel < out[j].Rel
	})
	if out == nil {
		out = []candidate{}
	}
	c.JSON(http.StatusOK, gin.H{"candidates": out, "truncated": truncated})
}
