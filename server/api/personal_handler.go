//go:build !lite

package api

import (
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/personal"
)

// PersonalHandler takes the phone's calendar and contacts. The phone first
// sends a manifest of every key and fingerprint it holds, and the node
// answers the keys it lacks; the phone then uploads those in batches. Rows go
// to the main database on this Mac, so sync keeps working while the data
// drive is unplugged.
type PersonalHandler struct {
	people *personal.Store
	cfg    *config.Config
	now    func() time.Time // nil = time.Now
}

type manifestRequest struct {
	DeviceID string                  `json:"device_id"`
	Items    []personal.ManifestItem `json:"items"`
}

type eventItemsRequest struct {
	DeviceID string               `json:"device_id"`
	Items    []personal.EventItem `json:"items"`
}

type contactItemsRequest struct {
	DeviceID string                 `json:"device_id"`
	Items    []personal.ContactItem `json:"items"`
}

// CalendarManifest is POST /api/calendar/manifest.
func (h *PersonalHandler) CalendarManifest(c *gin.Context) {
	h.manifest(c, personal.KindCalendar)
}

// ContactsManifest is POST /api/contacts/manifest.
func (h *PersonalHandler) ContactsManifest(c *gin.Context) {
	h.manifest(c, personal.KindContacts)
}

// manifest diffs the phone's full list of one kind against the node: rows
// the phone no longer lists are marked deleted, and the answer names the
// keys to upload.
func (h *PersonalHandler) manifest(c *gin.Context, kind personal.Kind) {
	if !h.allowed(c) {
		return
	}
	owner, ok := h.owner(c)
	if !ok {
		return
	}
	var req manifestRequest
	if !bindSyncJSON(c, &req) {
		return
	}
	device, msg := syncDeviceID(c, req.DeviceID)
	if msg != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": msg})
		return
	}
	for _, it := range req.Items {
		if it.Key == "" || it.FP == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid manifest"})
			return
		}
	}
	res, err := h.people.ApplyManifest(kind, owner, device, req.Items, h.clock())
	if err != nil {
		log.Printf("personal sync: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "sync failed"})
		return
	}
	if res.Need == nil {
		res.Need = []string{}
	}
	c.JSON(http.StatusOK, res)
}

// CalendarItems is POST /api/calendar/items: one batch of the events a
// manifest asked for.
func (h *PersonalHandler) CalendarItems(c *gin.Context) {
	if !h.allowed(c) {
		return
	}
	owner, ok := h.owner(c)
	if !ok {
		return
	}
	var req eventItemsRequest
	if !bindSyncJSON(c, &req) {
		return
	}
	device, msg := syncDeviceID(c, req.DeviceID)
	if msg != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": msg})
		return
	}
	if len(req.Items) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "no items"})
		return
	}
	if len(req.Items) > personal.MaxBatchItems {
		c.JSON(http.StatusBadRequest, gin.H{"error": "too many items"})
		return
	}
	saved, rejected, err := h.people.SaveEvents(owner, device, req.Items, h.clock())
	if err != nil {
		log.Printf("personal sync: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "sync failed"})
		return
	}
	if rejected == nil {
		rejected = []string{}
	}
	c.JSON(http.StatusOK, gin.H{"saved": saved, "rejected": rejected})
}

// ContactsItems is POST /api/contacts/items: one batch of the contacts a
// manifest asked for.
func (h *PersonalHandler) ContactsItems(c *gin.Context) {
	if !h.allowed(c) {
		return
	}
	owner, ok := h.owner(c)
	if !ok {
		return
	}
	var req contactItemsRequest
	if !bindSyncJSON(c, &req) {
		return
	}
	device, msg := syncDeviceID(c, req.DeviceID)
	if msg != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": msg})
		return
	}
	if len(req.Items) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "no items"})
		return
	}
	if len(req.Items) > personal.MaxBatchItems {
		c.JSON(http.StatusBadRequest, gin.H{"error": "too many items"})
		return
	}
	saved, rejected, err := h.people.SaveContacts(owner, device, req.Items, h.clock())
	if err != nil {
		log.Printf("personal sync: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "sync failed"})
		return
	}
	if rejected == nil {
		rejected = []string{}
	}
	c.JSON(http.StatusOK, gin.H{"saved": saved, "rejected": rejected})
}

// allowed applies the desktop's "允许手机备份" switch, which promises that
// phones can't back up to this computer while it is off. It writes the 403
// itself and reports whether the handler may go on.
func (h *PersonalHandler) allowed(c *gin.Context) bool {
	if h.cfg != nil && !h.cfg.MobileBackupEnabled {
		c.JSON(http.StatusForbidden, gin.H{"error": "mobile backup is disabled"})
		return false
	}
	return true
}

func (h *PersonalHandler) nodeUserID() string {
	if h.cfg == nil {
		return ""
	}
	return h.cfg.UserID
}

// owner is the account the rows belong to. A request with no credential
// (AuthMissing) or a refused one (AuthRejected) gets 401
// {"error":"authentication required"} and ok=false; otherwise authUserID(c),
// else nodeUserID() (the bundled desktop app, AuthLocal).
//
// Photos fall back to the node's owner even without a token, but a calendar
// or address book must not. These routes are relayed from the internet with
// no check on the way, and the AI reads these rows as the owner's own: an
// uncredentialed caller who learned the phone's device id could mark the
// owner's contacts deleted or plant rows the AI then trusts. The phone always
// sends its account token and device credential here, and there are no older
// clients to keep working. A refused token must not fall back either: a
// user whose login expired would otherwise file their contacts under
// the owner. A device credential is checked before the account token, so a
// phone that has one keeps its own account.
func (h *PersonalHandler) owner(c *gin.Context) (owner string, ok bool) {
	if status, _ := c.Get(authStatusKey); status == AuthMissing || status == AuthRejected {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "authentication required"})
		return "", false
	}
	if uid := authUserID(c); uid != "" {
		return uid, true
	}
	return h.nodeUserID(), true
}

func (h *PersonalHandler) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

// syncDeviceID picks the phone's device id: the X-Device-ID header, else the
// body's device_id; both present and different is refused. Returns (id, errMsg).
func syncDeviceID(c *gin.Context, bodyID string) (string, string) {
	header := getDeviceID(c)
	switch {
	case header == "" && bodyID == "":
		return "", "device_id is required"
	case header != "" && bodyID != "" && header != bodyID:
		return "", "device_id mismatch"
	case header != "":
		return header, ""
	default:
		return bodyID, ""
	}
}
