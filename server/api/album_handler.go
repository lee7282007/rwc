//go:build !lite

package api

import (
	"log"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
)

type AlbumHandler struct {
	db  *database.DB
	cfg *config.Config
}

// nodeUserID is the account this node belongs to, or "" when unbound.
func (h *AlbumHandler) nodeUserID() string {
	if h.cfg == nil {
		return ""
	}
	return h.cfg.UserID
}

// scope is the account this request acts as for visibility, "" meaning
// unrestricted — the node's owner and the bundled desktop app.
func (h *AlbumHandler) scope(c *gin.Context) string {
	return photoScope(c, h.nodeUserID())
}

// actingUser is the account to record as having done something. Unlike scope it
// names the node's owner rather than collapsing them to "", because an album
// needs a real owner id to hang its member list on.
func (h *AlbumHandler) actingUser(c *gin.Context) string {
	if uid := authUserID(c); uid != "" {
		return uid
	}
	return h.nodeUserID()
}

// role is the caller's role on an album: owner, contributor, viewer or "".
// The node's owner and the desktop app on this machine own every album.
func (h *AlbumHandler) role(c *gin.Context, album *model.SharedAlbum) string {
	scope := h.scope(c)
	if scope == "" {
		return database.RoleOwner
	}
	if album.OwnerUserID != "" && album.OwnerUserID == scope {
		return database.RoleOwner
	}
	role, err := h.db.AlbumRole(album.ID, scope)
	if err != nil {
		log.Printf("album role: %v", err)
		return ""
	}
	return role
}

// mayAdminister reports whether this request can rename, delete, or reshare an
// album. Any role is enough to look; only the album's owner can change it.
func (h *AlbumHandler) mayAdminister(c *gin.Context, album *model.SharedAlbum) bool {
	return h.role(c, album) == database.RoleOwner
}

// mayContribute reports whether this request can add photos to an album.
func (h *AlbumHandler) mayContribute(c *gin.Context, album *model.SharedAlbum) bool {
	r := h.role(c, album)
	return r == database.RoleOwner || r == database.RoleContributor
}

func validAudience(a string) bool {
	return a == database.AudienceMembers || a == database.AudienceAll
}

// loadVisibleAlbum fetches an album the caller is allowed to see, answering the
// request itself and returning nil when they are not.
func (h *AlbumHandler) loadVisibleAlbum(c *gin.Context) *model.SharedAlbum {
	album, err := h.db.GetAlbum(c.Param("id"))
	if err != nil || album == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "album not found"})
		return nil
	}
	visible, err := h.db.AlbumVisibleTo(album.ID, h.scope(c))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "visibility check failed"})
		return nil
	}
	if !visible {
		// 404, not 403: whether an album exists on another account is not this
		// account's business.
		c.JSON(http.StatusNotFound, gin.H{"error": "album not found"})
		return nil
	}
	return album
}

func (h *AlbumHandler) Create(c *gin.Context) {
	var req struct {
		Name     string `json:"name" binding:"required"`
		Audience string `json:"audience"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "name is required"})
		return
	}
	if req.Audience != "" && !validAudience(req.Audience) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "audience must be members or all"})
		return
	}

	album := &model.SharedAlbum{
		ID:          uuid.New().String(),
		Name:        req.Name,
		CreatedBy:   getDeviceID(c),
		OwnerUserID: h.actingUser(c),
	}

	if err := h.db.CreateAlbum(album); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "create failed"})
		return
	}

	if req.Audience == database.AudienceAll {
		if err := h.db.SetAlbumAudience(album.ID, req.Audience); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "create failed"})
			return
		}
	}

	// Re-fetch to get full data including device name
	album, _ = h.db.GetAlbum(album.ID)
	album.MyRole = database.RoleOwner
	c.JSON(http.StatusCreated, album)
}

func (h *AlbumHandler) List(c *gin.Context) {
	albums, err := h.db.ListAlbums(listScope(c, h.nodeUserID()))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "list failed"})
		return
	}
	if albums == nil {
		albums = []*model.SharedAlbum{}
	}
	names, me := h.names(), h.actingUser(c)
	for _, a := range albums {
		a.MyRole = h.role(c, a)
		if a.OwnerUserID != me {
			a.OwnerName = userName(names, a.OwnerUserID)
		}
	}
	c.JSON(http.StatusOK, gin.H{"albums": albums})
}

func (h *AlbumHandler) Get(c *gin.Context) {
	album := h.loadVisibleAlbum(c)
	if album == nil {
		return
	}

	// Paginate photos
	limit := 50
	if l := c.Query("limit"); l != "" {
		if v, err := strconv.Atoi(l); err == nil && v > 0 && v <= 200 {
			limit = v
		}
	}
	// Unscoped by owner on purpose: an album is the one place photos from
	// several accounts sit side by side. Being a member is the permission.
	photos, err := h.db.ListAlbumPhotos(album.ID, pageCursor(c), limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "list photos failed"})
		return
	}
	if photos == nil {
		photos = []*model.AlbumPhotoEntry{}
	}

	var nextCursor, nextBeforeID string
	if len(photos) == limit {
		last := photos[len(photos)-1]
		nextCursor, nextBeforeID = nextPageCursor(last.AddedAt, last.ID)
	}

	album.MyRole = h.role(c, album)
	names, me := h.names(), h.actingUser(c)
	if album.OwnerUserID != me {
		album.OwnerName = userName(names, album.OwnerUserID)
	}
	for _, p := range photos {
		if p.OwnerUserID != me {
			p.OwnerName = userName(names, p.OwnerUserID)
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"album":          album,
		"photos":         photos,
		"next_cursor":    nextCursor,
		"next_before_id": nextBeforeID,
	})
}

func (h *AlbumHandler) Update(c *gin.Context) {
	album := h.loadVisibleAlbum(c)
	if album == nil {
		return
	}
	if !h.mayAdminister(c, album) {
		c.JSON(http.StatusForbidden, gin.H{"error": "not album owner"})
		return
	}

	var req struct {
		Name     string `json:"name"`
		Audience string `json:"audience"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Name == "" && req.Audience == "") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "name or audience is required"})
		return
	}
	if req.Audience != "" && !validAudience(req.Audience) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "audience must be members or all"})
		return
	}

	if req.Name != "" {
		if err := h.db.UpdateAlbum(album.ID, req.Name); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "update failed"})
			return
		}
	}
	if req.Audience != "" {
		if err := h.db.SetAlbumAudience(album.ID, req.Audience); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "update failed"})
			return
		}
	}

	album, _ = h.db.GetAlbum(album.ID)
	album.MyRole = database.RoleOwner
	c.JSON(http.StatusOK, album)
}

func (h *AlbumHandler) Delete(c *gin.Context) {
	album := h.loadVisibleAlbum(c)
	if album == nil {
		return
	}
	if !h.mayAdminister(c, album) {
		c.JSON(http.StatusForbidden, gin.H{"error": "not album owner"})
		return
	}

	if err := h.db.DeleteAlbum(album.ID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "delete failed"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"deleted": album.ID})
}

func (h *AlbumHandler) AddPhotos(c *gin.Context) {
	album := h.loadVisibleAlbum(c)
	if album == nil {
		return
	}

	if !h.mayContribute(c, album) {
		c.JSON(http.StatusForbidden, gin.H{"error": "view-only on this album"})
		return
	}

	var req struct {
		PhotoIDs []string `json:"photo_ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.PhotoIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "photo_ids is required"})
		return
	}

	// You share only your own photos. Seeing one through an album is not
	// leave to pass it on, and that holds for the node's owner too: they can
	// look at everyone's photos, not hand them around.
	own, err := h.db.OwnsPhotos(h.actingUser(c), req.PhotoIDs)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "ownership check failed"})
		return
	}
	for _, pid := range req.PhotoIDs {
		if !own[pid] {
			c.JSON(http.StatusForbidden, gin.H{"error": "can only add your own photos"})
			return
		}
	}

	if err := h.db.AddPhotosToAlbum(album.ID, req.PhotoIDs, getDeviceID(c)); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "add failed"})
		return
	}

	role := h.role(c, album)
	album, _ = h.db.GetAlbum(album.ID)
	album.MyRole = role
	c.JSON(http.StatusOK, album)
}

func (h *AlbumHandler) RemovePhoto(c *gin.Context) {
	album := h.loadVisibleAlbum(c)
	if album == nil {
		return
	}
	photoID := c.Param("photo_id")

	// The album's owner can remove anything; anyone else only what they own.
	if !h.mayAdminister(c, album) {
		photo, err := h.db.GetPhoto(photoID)
		if err != nil || photo == nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "photo not found"})
			return
		}
		if photo.OwnerUserID != h.actingUser(c) {
			c.JSON(http.StatusForbidden, gin.H{"error": "no permission"})
			return
		}
	}

	if err := h.db.RemovePhotoFromAlbum(album.ID, photoID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "remove failed"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"removed": photoID})
}

// ── Members ──

func (h *AlbumHandler) ListMembers(c *gin.Context) {
	album := h.loadVisibleAlbum(c)
	if album == nil {
		return
	}
	h.writeMembers(c, album.ID)
}

func (h *AlbumHandler) AddMember(c *gin.Context) {
	album := h.loadVisibleAlbum(c)
	if album == nil {
		return
	}
	if !h.mayAdminister(c, album) {
		c.JSON(http.StatusForbidden, gin.H{"error": "not album owner"})
		return
	}

	var req struct {
		UserID string `json:"user_id" binding:"required"`
		// Role is contributor (the default: can add photos) or viewer.
		Role string `json:"role"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.UserID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "user_id is required"})
		return
	}
	if req.Role == "" {
		req.Role = database.RoleContributor
	}
	if !database.ValidGrantRole(req.Role) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "role must be contributor or viewer"})
		return
	}

	// Only this node's users: anyone else could never open it, and a typo
	// would sit on the list unnoticed.
	if ok, err := h.db.IsNodeUser(req.UserID); err != nil || !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "not a user of this node"})
		return
	}

	if err := h.db.SetAlbumMemberRole(album.ID, req.UserID, req.Role); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "add member failed"})
		return
	}
	h.writeMembers(c, album.ID)
}

func (h *AlbumHandler) RemoveMember(c *gin.Context) {
	album := h.loadVisibleAlbum(c)
	if album == nil {
		return
	}
	// The album's owner removes anyone; a member may leave.
	if !h.mayAdminister(c, album) && c.Param("user_id") != h.actingUser(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "not album owner"})
		return
	}

	if err := h.db.RemoveAlbumMember(album.ID, c.Param("user_id")); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "remove member failed"})
		return
	}
	h.writeMembers(c, album.ID)
}

func (h *AlbumHandler) writeMembers(c *gin.Context, albumID string) {
	members, err := h.db.ListAlbumMembers(albumID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "list members failed"})
		return
	}
	names := h.names()
	for _, m := range members {
		m.Name = userName(names, m.UserID)
	}
	c.JSON(http.StatusOK, gin.H{"members": members})
}

func (h *AlbumHandler) names() map[string]string {
	names, err := h.db.NodeUserNames()
	if err != nil {
		log.Printf("user names: %v", err)
	}
	return names
}
