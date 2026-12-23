//go:build !lite

package api

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/materials"
	"github.com/lee7282007/rwc/server/model"
)

// Materials and MaterialMedia are the node's 素材区, set by package main
// before SetupRouter; nil leaves the routes out (tests, the lite build).
var (
	Materials     *materials.Store
	MaterialMedia *materials.Media
)

// MaterialsHandler serves the 素材区: pictures, videos and sounds used for
// making things, apart from the photo library. Everyone sees their own.
//
//	GET    /api/materials?folder=&recursive=1&kind=&q=&trash=1&limit=&offset=
//	                                        → {materials}; no folder = every folder
//	GET    /api/materials/folders           → {folders: [{folder, count, skipped}], scanning}
//	POST   /api/materials?folder=&name=     multipart: folder?, name?, then file → 201 {material}
//	POST   /api/materials/folders           {folder} → 204
//	PATCH  /api/materials/folders           {from, to} → 204; 409 when to is there
//	POST   /api/materials/rescan            → 202, also while one is running
//	GET    /api/materials/:id               → {material}; the desktop app here also gets path
//	GET    /api/materials/:id/thumb         → JPEG; 404 while there is none
//	GET    /api/materials/:id/file?download=1 → the original, with ranges
//	GET    /api/materials/:id/play          → what a phone can play, with ranges;
//	                                        202 {status: "preparing", percent} while it is made
//	PATCH  /api/materials/:id               {folder?, name?} → {material}
//	DELETE /api/materials/:id               → 204, to the trash
//	POST   /api/materials/:id/undelete      → {material}
type MaterialsHandler struct {
	store *materials.Store
	media *materials.Media
	db    *database.DB
	cfg   *config.Config
}

func registerMaterialRoutes(api *gin.RouterGroup, s *materials.Store, m *materials.Media, db *database.DB, cfg *config.Config) {
	h := &MaterialsHandler{store: s, media: m, db: db, cfg: cfg}
	api.GET("/materials", h.List)
	api.POST("/materials", h.Upload)
	api.GET("/materials/folders", h.Folders)
	api.POST("/materials/folders", h.MakeFolder)
	api.PATCH("/materials/folders", h.MoveFolder)
	api.POST("/materials/rescan", h.Rescan)
	api.GET("/materials/:id", h.Get)
	api.GET("/materials/:id/thumb", h.Thumb)
	api.GET("/materials/:id/file", h.File)
	api.GET("/materials/:id/play", h.Play)
	api.PATCH("/materials/:id", h.Move)
	api.DELETE("/materials/:id", h.Delete)
	api.POST("/materials/:id/undelete", h.Undelete)
}

func (h *MaterialsHandler) nodeUserID() string {
	if h.cfg == nil {
		return ""
	}
	return h.cfg.UserID
}

func (h *MaterialsHandler) scope(c *gin.Context) string { return ownScope(c, h.nodeUserID()) }

func materialError(c *gin.Context, err error) {
	status, msg := http.StatusInternalServerError, err.Error()
	switch {
	case errors.Is(err, database.ErrMaterialNotFound):
		status, msg = http.StatusNotFound, "素材不存在"
	case errors.Is(err, materials.ErrFileGone), errors.Is(err, materials.ErrNoFolder):
		status = http.StatusNotFound
	case errors.Is(err, materials.ErrBadName), errors.Is(err, materials.ErrNotMedia), errors.Is(err, materials.ErrOutside):
		status = http.StatusBadRequest
	case errors.Is(err, materials.ErrExists), errors.Is(err, materials.ErrShared):
		status = http.StatusConflict
	case errors.Is(err, materials.ErrUnavailable):
		status = http.StatusServiceUnavailable
	}
	c.JSON(status, gin.H{"error": msg})
}

// material is the one the request names, when it is the caller's.
func (h *MaterialsHandler) material(c *gin.Context) (*model.Material, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid material id"})
		return nil, false
	}
	m, err := h.db.GetMaterial(h.scope(c), id)
	if err != nil {
		materialError(c, err)
		return nil, false
	}
	return m, true
}

func (h *MaterialsHandler) List(c *gin.Context) {
	limit, _ := strconv.Atoi(c.Query("limit"))
	if limit <= 0 {
		limit = 200
	}
	offset, _ := strconv.Atoi(c.Query("offset"))
	ms, err := h.db.ListMaterials(database.MaterialFilter{
		Owner:     h.scope(c),
		Folder:    strings.Trim(c.Query("folder"), "/"), // as it is on disk, not cleaned
		Recursive: c.Query("recursive") == "1",
		Kind:      c.Query("kind"),
		Query:     c.Query("q"),
		Deleted:   c.Query("trash") == "1",
		Limit:     min(limit, 500),
		Offset:    max(offset, 0),
	})
	if err != nil {
		materialError(c, err)
		return
	}
	body := gin.H{"materials": ms}
	if isLocalApp(c) {
		// The desktop app on this computer opens the folder itself.
		if root, err := h.store.Abs(materials.DirName); err == nil {
			body["root"] = root
		}
	}
	c.JSON(http.StatusOK, body)
}

func (h *MaterialsHandler) Folders(c *gin.Context) {
	fs, err := h.store.Folders(h.scope(c))
	if err != nil {
		materialError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"folders": fs, "scanning": h.store.Scanning()})
}

// Upload reads the form as it comes in, straight onto the data drive: a
// video may be larger than what is free where temporary files go.
func (h *MaterialsHandler) Upload(c *gin.Context) {
	if refuseIfDriveUnusable(c) {
		return
	}
	parts, err := c.Request.MultipartReader()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少文件（file）"})
		return
	}
	folder, name, tmp := c.Query("folder"), c.Query("name"), ""
	defer func() {
		if tmp != "" {
			os.Remove(tmp) // a no-op once it was moved into place
		}
	}()
	for {
		part, err := parts.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		switch part.FormName() {
		case "folder", "name":
			b, err := io.ReadAll(io.LimitReader(part, 4096))
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if part.FormName() == "folder" {
				folder = string(b)
			} else {
				name = string(b)
			}
		case "file":
			if tmp != "" {
				c.JSON(http.StatusBadRequest, gin.H{"error": "一次只能传一个文件"})
				return
			}
			if name == "" {
				name = part.FileName()
			}
			if _, err := materials.CheckName(name); err != nil {
				materialError(c, err) // before the whole file is sent
				return
			}
			if tmp, err = h.store.Stage(part); err != nil {
				materialError(c, err)
				return
			}
		}
	}
	if tmp == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少文件（file）"})
		return
	}
	m, err := h.store.Commit(h.scope(c), folder, name, tmp)
	if err != nil {
		materialError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"material": m})
}

func (h *MaterialsHandler) MakeFolder(c *gin.Context) {
	var req struct {
		Folder string `json:"folder"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.store.MakeFolder(req.Folder); err != nil {
		materialError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *MaterialsHandler) MoveFolder(c *gin.Context) {
	var req struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.store.MoveFolder(h.scope(c), req.From, req.To); err != nil {
		materialError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// Rescan looks at materials/ now. What it finds is the node owner's, whoever
// asks for the scan.
func (h *MaterialsHandler) Rescan(c *gin.Context) {
	if refuseIfDriveUnusable(c) {
		return
	}
	go func() {
		r, err := h.store.Rescan(h.nodeUserID())
		if err != nil && !errors.Is(err, materials.ErrScanning) {
			log.Printf("materials: rescan: %v", err)
		}
		materials.LogScan(r)
		h.store.WakeUpkeep()
	}()
	c.JSON(http.StatusAccepted, gin.H{"status": "scanning"})
}

func (h *MaterialsHandler) Get(c *gin.Context) {
	m, ok := h.material(c)
	if !ok {
		return
	}
	body := gin.H{"material": m}
	if isLocalApp(c) {
		if abs, err := h.store.File(m); err == nil {
			body["path"] = abs
		}
	}
	c.JSON(http.StatusOK, body)
}

func (h *MaterialsHandler) Thumb(c *gin.Context) {
	m, ok := h.material(c)
	if !ok || refuseIfDriveUnusable(c) {
		return
	}
	p := h.media.ThumbPath(m.ID)
	if _, err := os.Stat(p); err != nil || m.ThumbStatus != model.ThumbReady {
		c.JSON(http.StatusNotFound, gin.H{"error": "还没有封面", "thumb_status": m.ThumbStatus})
		return
	}
	// The file may change under the same id: look again each time (304).
	c.Header("Cache-Control", "private, no-cache")
	c.Header("Content-Type", "image/jpeg")
	http.ServeFile(c.Writer, c.Request, p)
}

// materialTypes are the types Go does not know everywhere: a player that is
// told the wrong one will not even try.
var materialTypes = map[string]string{
	"jpg": "image/jpeg", "jpeg": "image/jpeg", "png": "image/png", "heic": "image/heic", "heif": "image/heif",
	"webp": "image/webp", "gif": "image/gif", "tif": "image/tiff", "tiff": "image/tiff", "bmp": "image/bmp", "svg": "image/svg+xml",
	"mp4": "video/mp4", "mov": "video/quicktime", "m4v": "video/x-m4v", "mkv": "video/x-matroska", "webm": "video/webm",
	"avi": "video/x-msvideo", "wmv": "video/x-ms-wmv", "flv": "video/x-flv", "mpg": "video/mpeg",
	"mp3": "audio/mpeg", "wav": "audio/wav", "m4a": "audio/mp4", "aac": "audio/aac", "flac": "audio/flac",
	"ogg": "audio/ogg", "weba": "audio/webm",
}

func serveMaterial(c *gin.Context, abs, name, ext string) {
	disp := "inline"
	if c.Query("download") == "1" {
		disp = "attachment"
	}
	c.Header("Content-Disposition", fmt.Sprintf(`%s; filename="%s"; filename*=UTF-8''%s`, disp, asciiName(name), url.PathEscape(name)))
	c.Header("X-Content-Type-Options", "nosniff")
	if t := materialTypes[ext]; t != "" {
		c.Header("Content-Type", t)
	}
	if ext == "svg" {
		// An SVG is a page that can run scripts, and these come from anywhere.
		c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox")
	}
	http.ServeFile(c.Writer, c.Request, abs)
}

func (h *MaterialsHandler) File(c *gin.Context) {
	m, ok := h.material(c)
	if !ok || refuseIfDriveUnusable(c) {
		return
	}
	abs, err := h.store.File(m)
	if err != nil {
		materialError(c, err)
		return
	}
	serveMaterial(c, abs, m.Name, m.Ext)
}

func (h *MaterialsHandler) Play(c *gin.Context) {
	m, ok := h.material(c)
	if !ok || refuseIfDriveUnusable(c) {
		return
	}
	st, err := h.media.Play(m)
	if err != nil {
		materialError(c, err)
		return
	}
	if st.Path == "" {
		c.JSON(http.StatusAccepted, gin.H{"status": "preparing", "percent": st.Percent})
		return
	}
	ext := strings.ToLower(st.Path[strings.LastIndexByte(st.Path, '.')+1:])
	serveMaterial(c, st.Path, strings.TrimSuffix(m.Name, "."+m.Ext)+"."+ext, ext)
}

func (h *MaterialsHandler) Move(c *gin.Context) {
	m, ok := h.material(c)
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
	folder, name := m.Folder, m.Name
	if req.Folder != nil {
		folder = *req.Folder
	}
	if req.Name != nil {
		name = *req.Name
	}
	m, err := h.store.Move(h.scope(c), m.ID, folder, name)
	if err != nil {
		materialError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"material": m})
}

func (h *MaterialsHandler) Delete(c *gin.Context) {
	m, ok := h.material(c)
	if !ok {
		return
	}
	if err := h.store.Delete(h.scope(c), m.ID); err != nil {
		materialError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *MaterialsHandler) Undelete(c *gin.Context) {
	m, ok := h.material(c)
	if !ok {
		return
	}
	m, err := h.store.Undelete(h.scope(c), m.ID)
	if err != nil {
		materialError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"material": m})
}
