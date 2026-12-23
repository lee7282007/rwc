//go:build !lite

package api

import (
	"encoding/binary"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/storagehealth"
	"github.com/lee7282007/rwc/server/thumbnail"
)

// One relay round-trip costs about half a second whatever it carries, so
// fetching a grid tile at a time is the wrong shape: a screen of 40 remote
// thumbnails took ~14 seconds measured against the production relay, and the
// user just sees grey squares. Batched, the same 40 thumbnails are ~370 KB —
// one round-trip plus about a second of transfer.
//
// The response is framed binary rather than JSON because base64 would add a
// third again to the payload on a link measured at ~0.5 MB/s.
//
//	"PBTB" | version | repeated: uint16 idLen | id | uint32 dataLen | jpeg
//
// Every requested id comes back, with dataLen 0 when there is no thumbnail, so
// the client can cache the negative answer instead of re-asking forever.
const (
	thumbBatchMagic   = "PBTB"
	thumbBatchVersion = 1
	// A 5-column grid shows ~40 tiles; 200 covers a fast scroll without letting
	// one request pin an unbounded amount of memory.
	thumbBatchMaxIDs = 200
)

type thumbBatchRequest struct {
	IDs  []string `json:"ids"`
	Size string   `json:"size"`
}

// ThumbBatch serves many thumbnails in a single response.
func (h *PhotoHandler) ThumbBatch(c *gin.Context) {
	var req thumbBatchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	if len(req.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "no ids"})
		return
	}
	if len(req.IDs) > thumbBatchMaxIDs {
		c.JSON(http.StatusBadRequest, gin.H{"error": "too many ids"})
		return
	}

	tier, ok := thumbTier(req.Size)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid size"})
		return
	}

	// One lookup for the whole batch, and none at all for an unscoped caller —
	// a nil map means "everything is visible".
	var visible map[string]bool
	if scope := photoScope(c, h.nodeUserID()); scope != "" {
		var err error
		if visible, err = h.db.VisibleIDs(scope, req.IDs); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "scope lookup failed"})
			return
		}
	}

	c.Header("Content-Type", "application/octet-stream")
	c.Header("Cache-Control", "no-store")
	c.Status(http.StatusOK)
	w := c.Writer

	var header [2]byte
	var length [4]byte
	w.WriteString(thumbBatchMagic)
	w.Write([]byte{thumbBatchVersion})

	for _, id := range req.IDs {
		// Another account's photo comes back empty, exactly like one that has
		// no thumbnail — the response says nothing about which it was.
		var data []byte
		if visible == nil || visible[id] {
			if data = h.readThumb(id, tier); data == nil {
				h.remakeThumb(id)
			}
		}

		binary.BigEndian.PutUint16(header[:], uint16(len(id)))
		w.Write(header[:])
		w.WriteString(id)
		binary.BigEndian.PutUint32(length[:], uint32(len(data)))
		w.Write(length[:])
		if len(data) > 0 {
			w.Write(data)
		}
	}
}

// readThumb returns a stored thumbnail, or nil when there isn't one (the
// caller then queues it to be made, see remakeThumb).
func (h *PhotoHandler) readThumb(id, tier string) []byte {
	// Ids are client-supplied and become part of a filesystem path. Real ones
	// are UUIDs, optionally with a "#live" suffix — nothing that walks.
	if id == "" || len(id) > 128 || strings.ContainsAny(id, "/\\") || strings.Contains(id, "..") {
		return nil
	}
	if !storagehealth.Usable() {
		return nil
	}
	data, err := os.ReadFile(h.store.ThumbnailPath(id, tier))
	if err != nil {
		return nil
	}
	return data
}

// remakeThumb queues a thumbnail the batch found missing, so the next ask
// for it finds it. The database can say a photo has thumbnails that are not
// on disk (the data folder moved without them; 22401 of 22727 on the Mac in
// November 2026), and then a photo kept only on the computer showed a blank
// tile on the phone forever. Each photo is queued once however often it is
// asked for (Worker.EnqueueMissing).
func (h *PhotoHandler) remakeThumb(id string) {
	if h.thumbWorker == nil || !storagehealth.Usable() {
		return
	}
	photo, err := h.db.GetPhoto(id)
	if err != nil || photo == nil {
		return
	}
	orig, err := h.store.OriginalPath(photo.ID, filepath.Ext(photo.Filename))
	if err != nil {
		return
	}
	h.thumbWorker.EnqueueMissing(thumbnail.Job{PhotoID: photo.ID, OriginalPath: orig})
}

// thumbTier maps the client's size alias to a stored tier name. Empty means the
// grid tier, which is what the batch endpoint exists to serve.
func thumbTier(size string) (string, bool) {
	switch size {
	case "", "small", "thumb":
		return "thumb", true
	case "tiny":
		return "tiny", true
	case "medium", "large", "preview":
		return "preview", true
	}
	return "", false
}
