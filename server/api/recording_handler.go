//go:build !lite

package api

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/storagehealth"
	"github.com/lee7282007/rwc/server/transcribe"
)

// RecordingHandler serves meeting recordings: resumable upload into the
// 录音 folder, listing, renaming and playback.
//
// Uploads reuse the photo chunk endpoints (PUT /api/photos/resumable/:id):
// only opening and completing a session differ, because a recording is
// filed by title and date rather than into the photo library.
//
//	POST  /api/recordings/upload/init           → {upload_id, offset} | {duplicate, recording}
//	PUT   /api/photos/resumable/:id?offset=N    → {offset}
//	POST  /api/recordings/upload/:id/complete   → 201 recording | 409 {missing}
//
// A meeting with videos and photos sends its item list (meeting_id, items)
// with init. The videos and photos go to the photo library first, through
// the photo upload; complete answers 409 with the ids of any it cannot find
// there yet and keeps the audio, so the phone uploads those and completes
// again.
//
//	GET   /api/recordings                       → {recordings, folder?}
//	PATCH /api/recordings/:id                   {title}
//	GET   /api/recordings/:id/file
type RecordingHandler struct {
	db          *database.DB
	store       *storage.Storage
	cfg         *config.Config
	transcriber *transcribe.Worker
}

type recordingUploadMeta struct {
	Kind        string `json:"kind"`
	Checksum    string `json:"checksum"`
	Size        int64  `json:"size"`
	Title       string `json:"title"`
	DurationMs  int64  `json:"duration_ms"`
	RecordedAt  string `json:"recorded_at"`
	TzOffsetMin int    `json:"tz_offset_min"`
	DeviceID    string `json:"device_id"`
	// MeetingID is the phone's id for a meeting; Items its pieces in any
	// order. Both empty for a plain recording.
	MeetingID string            `json:"meeting_id,omitempty"`
	Items     []meetingItemMeta `json:"items,omitempty"`
}

const recordingUploadKind = "recording"

func (h *RecordingHandler) nodeUserID() string {
	if h.cfg == nil {
		return ""
	}
	return h.cfg.UserID
}

func (h *RecordingHandler) owner(c *gin.Context) string {
	if uid := authUserID(c); uid != "" {
		return uid
	}
	return h.nodeUserID()
}

// maySee: everyone reaches only their own recordings, the node's owner
// included (ownScope). Refusals answer 404, as with photos.
func (h *RecordingHandler) maySee(c *gin.Context, r *model.Recording) bool {
	scope := ownScope(c, h.nodeUserID())
	return scope == "" || scope == r.OwnerUserID
}

// withPath fills in the absolute path for the desktop app beside the node;
// phones have no use for a path on another machine.
func (h *RecordingHandler) withPath(c *gin.Context, r *model.Recording) *model.Recording {
	if isDesktop(c) {
		r.Path = h.store.RecordingPath(r.RelPath)
	}
	return r
}

// withItems adds a meeting's items to an answer about a recording the node
// already has: the phone checks them before it frees its own copies.
func (h *RecordingHandler) withItems(r *model.Recording) *model.Recording {
	if items, err := h.db.MeetingItems(r.ID); err == nil {
		r.Items = items
	}
	return r
}

func (h *RecordingHandler) UploadInit(c *gin.Context) {
	if refuseIfStorageBlocked(c, h.store) {
		return
	}
	var req recordingUploadMeta
	if err := c.ShouldBindJSON(&req); err != nil || req.Checksum == "" || req.Size <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "checksum and size are required"})
		return
	}
	if _, err := time.Parse(time.RFC3339, req.RecordedAt); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "recorded_at must be RFC 3339"})
		return
	}
	if msg := checkMeetingItems(req.Items); msg != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": msg})
		return
	}
	req.Kind = recordingUploadKind
	req.DeviceID = getDeviceID(c)

	duplicate := func() bool {
		existing, err := h.db.RecordingByChecksum(req.DeviceID, req.Checksum)
		if err != nil || existing == nil {
			return false
		}
		c.JSON(http.StatusOK, gin.H{"duplicate": true, "recording": h.withPath(c, h.withItems(existing))})
		return true
	}
	if duplicate() {
		return
	}

	// Keyed apart from photo sessions: the same bytes could in principle be
	// sent both ways, and the two must not share a staging file.
	id := resumableUploadID(req.DeviceID, "recording\x00"+req.Checksum)
	mu := resumableLock(id)
	mu.Lock()
	defer mu.Unlock()

	// Again under the lock: a complete for this recording may have held it
	// while we waited, and a fresh .json now would be an orphan session.
	if duplicate() {
		return
	}

	partPath, metaPath, err := stagingPaths(h.store, id)
	if err != nil {
		driveFailure(c, err, http.StatusInternalServerError, gin.H{"error": "staging dir unavailable"}, nil)
		return
	}
	if refuseIfItemWontFit(c, req.Size, partPath) {
		return
	}
	metaBytes, _ := json.Marshal(req)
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

func (h *RecordingHandler) UploadComplete(c *gin.Context) {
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

	partPath, metaPath, err := stagingPaths(h.store, id)
	if err != nil {
		driveFailure(c, err, http.StatusInternalServerError, gin.H{"error": "staging dir unavailable"}, nil)
		return
	}
	metaBytes, err := os.ReadFile(metaPath)
	if err != nil {
		driveFailure(c, err, http.StatusNotFound, gin.H{"error": "unknown upload session"}, nil)
		return
	}
	var meta recordingUploadMeta
	if err := json.Unmarshal(metaBytes, &meta); err != nil || meta.Kind != recordingUploadKind {
		c.JSON(http.StatusNotFound, gin.H{"error": "not a recording upload"})
		return
	}

	// A retried complete after a lost response: the first one already filed it.
	if existing, _ := h.db.RecordingByChecksum(meta.DeviceID, meta.Checksum); existing != nil {
		os.Remove(partPath)
		os.Remove(metaPath)
		c.JSON(http.StatusConflict, gin.H{"error": "duplicate", "recording": h.withPath(c, h.withItems(existing))})
		return
	}

	checksum, size, err := checksumFile(partPath)
	if err != nil {
		driveFailure(c, err, http.StatusInternalServerError, gin.H{"error": "checksum failed"}, nil)
		return
	}
	if size != meta.Size || checksum != meta.Checksum {
		os.Remove(partPath)
		os.Remove(metaPath)
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": "checksum mismatch", "expected": meta.Checksum, "received": checksum, "size": size,
		})
		return
	}

	src, durationMs := partPath, meta.DurationMs
	var items []model.MeetingItem
	if len(meta.Items) > 0 {
		m, err := h.assembleMeeting(partPath, meta)
		if missing, ok := asMissing(err); ok {
			// The staged audio stays; complete again once these are uploaded.
			c.JSON(http.StatusConflict, gin.H{"error": "meeting items missing", "missing": missing})
			return
		}
		if err != nil {
			log.Printf("meeting: %v", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "meeting assembly failed"})
			return
		}
		src, durationMs, items = m.path, m.durationMs, m.items
		if info, err := os.Stat(src); err == nil {
			size = info.Size()
		}
	}

	recordedAt, _ := time.Parse(time.RFC3339, meta.RecordedAt)
	title := storage.SanitizeRecordingTitle(meta.Title)
	rel, err := h.store.PlaceRecording(src, title, recordedAt, meta.TzOffsetMin)
	if err != nil {
		// The staged files stay for a later complete.
		if src != partPath {
			os.Remove(src)
		}
		driveFailure(c, err, http.StatusInternalServerError, gin.H{"error": "store failed"}, nil)
		return
	}
	if src != partPath {
		os.Remove(partPath)
	}
	os.Remove(metaPath)

	// Checksum stays the phone's: it is how a retried upload is recognised,
	// even when the stored file is the spliced meeting.
	r := &model.Recording{
		ID: uuid.NewString(), Title: title, RelPath: rel, Size: size,
		DurationMs: durationMs, RecordedAt: recordedAt.UTC(), TzOffsetMin: meta.TzOffsetMin,
		Checksum: checksum, DeviceID: meta.DeviceID, OwnerUserID: h.owner(c), Items: items,
	}
	if err := h.db.CreateRecording(r); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "record failed"})
		return
	}
	go h.store.CopyRecordingToSecondary(rel)
	if h.transcriber != nil {
		if !h.transcriber.Enqueue(transcribe.Job{Kind: model.TranscriptRecording, ID: r.ID}) {
			log.Printf("transcribe: queue full, %s %s left for the next backfill", model.TranscriptRecording, r.ID)
		}
	}
	c.JSON(http.StatusCreated, h.withPath(c, r))
}

func (h *RecordingHandler) List(c *gin.Context) {
	all, err := h.db.ListRecordings(ownScope(c, h.nodeUserID()))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "list failed"})
		return
	}
	// A file someone deleted in Finder is gone for good; listing it would
	// only offer a play button that fails.
	// With the drive missing or stuck every file would look deleted (or the
	// Stat would never return): list them all, and let playing say why not.
	usable := storagehealth.Usable()
	out := make([]*model.Recording, 0, len(all))
	for _, r := range all {
		if !usable {
			out = append(out, h.withPath(c, r))
			continue
		}
		if _, err := os.Stat(h.store.RecordingPath(r.RelPath)); err != nil {
			continue
		}
		out = append(out, h.withPath(c, r))
	}
	body := gin.H{"recordings": out}
	if isDesktop(c) {
		body["folder"] = h.store.RecordingsDir()
	}
	c.JSON(http.StatusOK, body)
}

func (h *RecordingHandler) find(c *gin.Context) *model.Recording {
	r, err := h.db.GetRecording(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "lookup failed"})
		return nil
	}
	if r == nil || !h.maySee(c, r) {
		c.JSON(http.StatusNotFound, gin.H{"error": "recording not found"})
		return nil
	}
	return r
}

func (h *RecordingHandler) Rename(c *gin.Context) {
	var req struct {
		Title string `json:"title"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Title) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "title is required"})
		return
	}
	r := h.find(c)
	if r == nil {
		return
	}
	title := storage.SanitizeRecordingTitle(req.Title)
	rel, err := h.store.RenameRecording(r.RelPath, title, r.RecordedAt, r.TzOffsetMin)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "rename failed"})
		return
	}
	if err := h.db.UpdateRecordingTitle(r.ID, title, rel); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "rename failed"})
		return
	}
	r.Title, r.RelPath = title, rel
	c.JSON(http.StatusOK, h.withPath(c, r))
}

func (h *RecordingHandler) File(c *gin.Context) {
	r := h.find(c)
	if r == nil {
		return
	}
	if refuseIfDriveUnusable(c) {
		return
	}
	path := h.store.RecordingPath(r.RelPath)
	if _, err := os.Stat(path); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "file missing"})
		return
	}
	c.Header("Content-Type", "audio/mp4")
	// ServeFile answers Range requests, which players need to seek.
	http.ServeFile(c.Writer, c.Request, path)
}
