package api

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/documents"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/sharedcfg"
)

// The projects root's cleanup list (根目录清理清单, design doc phase 4):
//
//	GET  /api/documents/project-root          → {root, items}: what lies loose
//	                                             in the projects root
//	POST /api/documents/project-root/remove   {name}: an empty 新对话 folder
//	                                             goes, and its project leaves
//	                                             the 项目 list (archived)
//	POST /api/documents/project-root/archive  {name}: a loose file is copied
//	                                             into 文档区 (项目归档/根目录)
//
// Nothing goes without the owner pressing for it, and only the desktop app
// on this computer may: what can be removed is an empty folder, never a
// file.

// Kinds of item on the list.
const (
	rootEmptyChat  = "empty_chat"    // a 新对话 folder with nothing in it
	rootChatNoFile = "chat_no_files" // a 新对话 folder with only rwc's own checkpoints
	rootUnlisted   = "unlisted"      // a folder that is not a project of the 项目名册
	rootLooseFile  = "loose_file"    // a file lying in the root itself
)

// RootArchiveFolder is where loose files of the projects root go in 文档区.
const RootArchiveFolder = "项目归档/根目录"

type rootItem struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Kind     string `json:"kind"`
	Size     int64  `json:"size,omitempty"`
	Modified int64  `json:"modified"`
	// Document: a loose file 文档区 can hold (archived: already there).
	Document bool `json:"document,omitempty"`
	Archived bool `json:"archived,omitempty"`
}

func (h *DocumentsHandler) registryNames() map[string]sharedcfg.Project {
	out := map[string]sharedcfg.Project{}
	if h.cfg == nil {
		return out
	}
	reg, err := sharedcfg.OpenStore(filepath.Join(h.cfg.StateDir(), "projects")).Load()
	if err != nil {
		return out
	}
	for _, p := range reg.Projects {
		out[p.Name] = p
	}
	return out
}

// chatFolderState says whether a 新对话 folder holds nothing, only
// rwc's own .rwc (checkpoints), or real files.
func chatFolderState(dir string) string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	state := rootEmptyChat
	for _, e := range ents {
		switch e.Name() {
		case ".DS_Store":
		case ".rwc":
			state = rootChatNoFile
		default:
			return ""
		}
	}
	return state
}

func (h *DocumentsHandler) ProjectRootReview(c *gin.Context) {
	if !isLocalApp(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "只能在这台电脑的桌面端整理"})
		return
	}
	root := h.cfg.ProjectRoot()
	items := []rootItem{}
	if root == "" {
		c.JSON(http.StatusOK, gin.H{"root": "", "items": items})
		return
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		docError(c, err)
		return
	}
	reg := h.registryNames()
	archived := map[string]bool{}
	if docs, err := h.db.ListDocuments(database.DocumentFilter{Owner: h.scope(c), Folder: RootArchiveFolder, Limit: 5000}); err == nil {
		for _, d := range docs {
			archived[d.Name] = true
		}
	}
	for _, e := range ents {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		path := filepath.Join(root, name)
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		it := rootItem{Name: name, Path: path, Modified: info.ModTime().Unix()}
		switch {
		case info.IsDir():
			if strings.HasPrefix(name, "chat-") {
				if st := chatFolderState(path); st != "" {
					it.Kind = st
					break
				}
			}
			if _, ok := reg[name]; !ok {
				it.Kind = rootUnlisted
			}
		case info.Mode().IsRegular():
			it.Kind, it.Size = rootLooseFile, info.Size()
			it.Document = importExts[documents.Ext(name)]
			it.Archived = archived[name]
		}
		if it.Kind != "" {
			items = append(items, it)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Kind < items[j].Kind })
	c.JSON(http.StatusOK, gin.H{"root": root, "items": items})
}

// rootEntry is name in the projects root, refused when it is anything else.
func (h *DocumentsHandler) rootEntry(c *gin.Context) (string, string, bool) {
	if !isLocalApp(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "只能在这台电脑的桌面端整理"})
		return "", "", false
	}
	var req struct {
		Name string `json:"name"`
	}
	root := h.cfg.ProjectRoot()
	if err := c.ShouldBindJSON(&req); err != nil || req.Name == "" || root == "" ||
		req.Name != filepath.Base(req.Name) || strings.HasPrefix(req.Name, ".") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "名字不对"})
		return "", "", false
	}
	return root, req.Name, true
}

func (h *DocumentsHandler) RemoveRootChat(c *gin.Context) {
	root, name, ok := h.rootEntry(c)
	if !ok {
		return
	}
	dir := filepath.Join(root, name)
	if !strings.HasPrefix(name, "chat-") || chatFolderState(dir) != rootEmptyChat {
		c.JSON(http.StatusBadRequest, gin.H{"error": "只能删空的新对话文件夹"})
		return
	}
	// The project leaves the 项目 list first, so the regular pull does not
	// make the folder again; only the 主节点 keeps the list.
	if p, listed := h.registryNames()[name]; listed && !p.Archived {
		if role := selfRole(); role != "" && role != "primary" {
			c.JSON(http.StatusConflict, gin.H{"error": "项目名册在主节点上，到主节点的桌面端去删"})
			return
		}
		p.Archived = true
		if err := sharedcfg.OpenStore(filepath.Join(h.cfg.StateDir(), "projects")).Put(p); err != nil {
			docError(c, err)
			return
		}
	}
	_ = os.Remove(filepath.Join(dir, ".DS_Store"))
	if err := os.Remove(dir); err != nil {
		docError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *DocumentsHandler) ArchiveRootFile(c *gin.Context) {
	if refuseIfDriveUnusable(c) {
		return
	}
	root, name, ok := h.rootEntry(c)
	if !ok {
		return
	}
	f, err := os.Open(filepath.Join(root, name))
	if err != nil {
		docError(c, err)
		return
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		docError(c, errors.Join(err, errors.New("只能归档文件")))
		return
	}
	d, outcome, err := h.docs.Put(documents.PutInput{Owner: h.scope(c), Folder: RootArchiveFolder, Name: name,
		Source: model.DocSourceImport, SourceRef: ":" + name, Author: h.author(c), Body: f})
	if err != nil {
		docError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"document": d, "outcome": outcome})
}
