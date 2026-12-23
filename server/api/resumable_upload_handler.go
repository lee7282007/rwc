//go:build !lite

package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/storage"
)

// Resumable uploads let clients send large files (videos) in chunks and
// continue after an interruption instead of restarting the whole transfer.
// A session is identified deterministically by (device, checksum), so a
// client that lost all local state can re-init and learn the saved offset.
//
// Lifecycle:
//
//	POST /api/photos/resumable/init                → {upload_id, offset} or {duplicate:true}
//	PUT  /api/photos/resumable/:id?offset=N (body) → {offset} or 409 {offset}
//	GET  /api/photos/resumable/:id                 → {offset}
//	POST /api/photos/resumable/:id/complete        → 201 photo JSON

type resumableMeta struct {
	Checksum    string `json:"checksum"`
	Size        int64  `json:"size"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	AssetID     string `json:"asset_id"`
	TakenAt     string `json:"taken_at"`
	LocalAlbums string `json:"local_albums"`
	DeviceID    string `json:"device_id"`
	// Whose upload it is; set by the node, never taken from the request.
	OwnerUserID string `json:"owner_user_id,omitempty"`
}

// openPartForAppend opens a session's part file for the next chunk; a seam
// for the test of a write that fails mid-chunk.
var openPartForAppend = func(path string) (io.WriteCloser, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
}

var (
	resumableLocks   sync.Map // upload id -> *sync.Mutex; entries are never deleted
	resumableIDShape = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func resumableLock(id string) *sync.Mutex {
	mu, _ := resumableLocks.LoadOrStore(id, &sync.Mutex{})
	return mu.(*sync.Mutex)
}

func resumableUploadID(deviceID, checksum string) string {
	sum := sha256.Sum256([]byte(deviceID + "\x00" + checksum))
	return hex.EncodeToString(sum[:])
}

func (h *PhotoHandler) resumablePaths(id string) (part, meta string, err error) {
	return stagingPaths(h.store, id)
}

// stagingPaths is where a resumable session keeps its bytes and its metadata.
// Photos and recordings share the chunk endpoints, so they share this too.
func stagingPaths(store *storage.Storage, id string) (part, meta string, err error) {
	dir, err := store.StagingDir()
	if err != nil {
		return "", "", err
	}
	return filepath.Join(dir, id+".part"), filepath.Join(dir, id+".json"), nil
}

func (h *PhotoHandler) ResumableInit(c *gin.Context) {
	if h.cfg != nil && !h.cfg.MobileBackupEnabled {
		c.JSON(http.StatusForbidden, gin.H{"error": "mobile backup is disabled"})
		return
	}
	if refuseIfStorageBlocked(c, h.store) {
		return
	}

	var req resumableMeta
	if err := c.ShouldBindJSON(&req); err != nil || req.Checksum == "" || req.Size <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "checksum and size are required"})
		return
	}
	req.DeviceID = getDeviceID(c)
	req.OwnerUserID = h.uploadOwner(c)

	// Already backed up? Tell the client immediately, mirroring the 409 the
	// multipart path returns.
	duplicate := func() bool {
		existing, _ := h.db.CheckDuplicates(req.OwnerUserID, []string{req.Checksum})
		if len(existing) == 0 {
			return false
		}
		c.JSON(http.StatusOK, gin.H{"duplicate": true, "checksum": req.Checksum})
		return true
	}
	if duplicate() {
		return
	}

	id := resumableUploadID(req.DeviceID, req.Checksum)
	mu := resumableLock(id)
	mu.Lock()
	defer mu.Unlock()

	// Again under the lock: a complete for this same file may have held it
	// while we waited. Writing a fresh .json now would leave a session for
	// bytes that are already stored, which nothing would ever finish.
	if duplicate() {
		return
	}

	partPath, metaPath, err := h.resumablePaths(id)
	if err != nil {
		driveFailure(c, err, http.StatusInternalServerError, gin.H{"error": "staging dir unavailable"}, nil)
		return
	}
	if refuseIfItemWontFit(c, req.Size, partPath) {
		return
	}

	metaBytes, err := json.Marshal(req)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "meta encode failed"})
		return
	}
	if err := os.WriteFile(metaPath, metaBytes, 0644); err != nil {
		driveFailure(c, err, http.StatusInternalServerError, gin.H{"error": "meta write failed"}, nil)
		return
	}

	offset := int64(0)
	if info, err := os.Stat(partPath); err == nil {
		offset = info.Size()
	}
	c.JSON(http.StatusOK, gin.H{"upload_id": id, "offset": offset})
}

func (h *PhotoHandler) ResumableStatus(c *gin.Context) {
	id := c.Param("id")
	if !resumableIDShape.MatchString(id) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid upload id"})
		return
	}
	partPath, metaPath, err := h.resumablePaths(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "staging dir unavailable"})
		return
	}
	if _, err := os.Stat(metaPath); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "unknown upload session"})
		return
	}
	offset := int64(0)
	if info, err := os.Stat(partPath); err == nil {
		offset = info.Size()
	}
	c.JSON(http.StatusOK, gin.H{"upload_id": id, "offset": offset})
}

func (h *PhotoHandler) ResumableAppend(c *gin.Context) {
	id := c.Param("id")
	if !resumableIDShape.MatchString(id) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid upload id"})
		return
	}
	if refuseIfStorageBlocked(c, h.store) {
		return
	}
	claimedOffset, err := strconv.ParseInt(c.Query("offset"), 10, 64)
	if err != nil || claimedOffset < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "offset query param is required"})
		return
	}

	mu := resumableLock(id)
	mu.Lock()
	defer mu.Unlock()

	partPath, metaPath, err := h.resumablePaths(id)
	if err != nil {
		driveFailure(c, err, http.StatusInternalServerError, gin.H{"error": "staging dir unavailable"}, nil)
		return
	}
	metaBytes, err := os.ReadFile(metaPath)
	if err != nil {
		driveFailure(c, err, http.StatusNotFound, gin.H{"error": "unknown upload session"}, nil)
		return
	}
	var meta resumableMeta
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "meta read failed"})
		return
	}

	current := int64(0)
	if info, err := os.Stat(partPath); err == nil {
		current = info.Size()
	}
	if claimedOffset != current {
		c.JSON(http.StatusConflict, gin.H{"error": "offset mismatch", "offset": current})
		return
	}

	f, err := openPartForAppend(partPath)
	if err != nil {
		driveFailure(c, err, http.StatusInternalServerError, gin.H{"error": "open staging file failed"}, nil)
		return
	}
	written, copyErr := io.Copy(f, c.Request.Body)
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil {
		// A short append leaves the file in a valid resumable state; the
		// client re-syncs via the returned offset on its next attempt.
		n := current + written
		body := gin.H{"error": "write failed", "offset": n}
		if werr := writeSideError(copyErr, closeErr); werr != nil {
			driveFailure(c, werr, http.StatusInternalServerError, body, gin.H{"offset": n})
			return
		}
		c.JSON(http.StatusInternalServerError, body)
		return
	}
	newOffset := current + written
	if newOffset > meta.Size {
		os.Remove(partPath)
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{
			"error": fmt.Sprintf("received %d bytes, expected at most %d", newOffset, meta.Size),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{"offset": newOffset})
}

func (h *PhotoHandler) ResumableComplete(c *gin.Context) {
	id := c.Param("id")
	if !resumableIDShape.MatchString(id) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid upload id"})
		return
	}
	if refuseIfStorageBlocked(c, h.store) {
		return
	}

	mu := resumableLock(id)
	mu.Lock()
	defer mu.Unlock()

	partPath, metaPath, err := h.resumablePaths(id)
	if err != nil {
		driveFailure(c, err, http.StatusInternalServerError, gin.H{"error": "staging dir unavailable"}, nil)
		return
	}
	metaBytes, err := os.ReadFile(metaPath)
	if err != nil {
		driveFailure(c, err, http.StatusNotFound, gin.H{"error": "unknown upload session"}, nil)
		return
	}
	var meta resumableMeta
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "meta read failed"})
		return
	}

	checksum, size, err := checksumFile(partPath)
	if err != nil {
		driveFailure(c, err, http.StatusInternalServerError, gin.H{"error": "checksum failed"}, nil)
		return
	}
	if size != meta.Size || checksum != meta.Checksum {
		// Corrupt or incomplete data: discard so the client restarts cleanly.
		os.Remove(partPath)
		os.Remove(metaPath)
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error":    "checksum mismatch",
			"expected": meta.Checksum,
			"received": checksum,
			"size":     size,
		})
		return
	}

	photo, status, errBody := h.persistUploadedPhoto(partPath, uploadMeta{
		Filename:      meta.Filename,
		ContentType:   meta.ContentType,
		TakenAtField:  meta.TakenAt,
		DeviceID:      getDeviceID(c),
		ClientAssetID: meta.AssetID,
		LocalAlbumRaw: meta.LocalAlbums,
		OwnerUserID:   h.uploadOwner(c),
	})
	if status == http.StatusServiceUnavailable {
		// The drive refused the original: keep the staged bytes for a later
		// complete once it is fine again.
		c.JSON(status, errBody)
		return
	}
	os.Remove(partPath)
	os.Remove(metaPath)
	// The lock stays in resumableLocks: a request already waiting on it holds
	// this mutex, and dropping the entry would hand the next request a
	// different one for the same id.
	if photo == nil {
		c.JSON(status, errBody)
		return
	}
	c.JSON(http.StatusCreated, photo)
}
