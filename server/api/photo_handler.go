//go:build !lite

package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gabriel-vasile/mimetype"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/thumbnail"
	"github.com/lee7282007/rwc/server/transcode"
	"github.com/lee7282007/rwc/server/transcribe"
	"github.com/lee7282007/rwc/server/util"
)

type PhotoHandler struct {
	db          *database.DB
	store       *storage.Storage
	thumbWorker *thumbnail.Worker
	transcoder  *transcode.Worker
	transcriber *transcribe.Worker
	cfg         *config.Config
}

func (h *PhotoHandler) Upload(c *gin.Context) {
	if h.cfg != nil && !h.cfg.MobileBackupEnabled {
		c.JSON(http.StatusForbidden, gin.H{"error": "mobile backup is disabled"})
		return
	}
	// Before the body is read: the multipart temp file is on the boot disk,
	// but the original is not.
	if refuseIfStorageBlocked(c, h.store) {
		return
	}
	file, header, err := c.Request.FormFile("file")
	filename := ""
	uploadedContentType := ""
	tempPath := ""
	if err == nil {
		defer file.Close()
		filename = header.Filename
		uploadedContentType = header.Header.Get("Content-Type")
		tempPath, err = saveUploadToTemp(file)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "read file failed"})
			return
		}
	} else {
		var values []string
		if c.Request.MultipartForm != nil {
			values = c.Request.MultipartForm.Value["file"]
		}
		if len(values) == 0 {
			fileKeys := []string{}
			formKeys := []string{}
			if c.Request.MultipartForm != nil {
				for key := range c.Request.MultipartForm.File {
					fileKeys = append(fileKeys, key)
				}
				for key := range c.Request.MultipartForm.Value {
					formKeys = append(formKeys, key)
				}
			}
			log.Printf("upload: missing file field: content_type=%q content_length=%d err=%v",
				c.GetHeader("Content-Type"), c.Request.ContentLength, err)
			log.Printf("upload: parsed multipart keys: files=%v values=%v", fileKeys, formKeys)
			c.JSON(http.StatusBadRequest, gin.H{"error": "file is required"})
			return
		}
		tempPath, err = saveUploadToTemp(strings.NewReader(values[0]))
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "read file failed"})
			return
		}
		if filenames := c.Request.MultipartForm.Value["filename"]; len(filenames) > 0 {
			filename = filenames[0]
		}
	}
	defer os.Remove(tempPath)
	if filename == "" {
		filename = c.PostForm("filename")
	}

	photo, status, errBody := h.persistUploadedPhoto(tempPath, uploadMeta{
		Filename:      filename,
		ContentType:   uploadedContentType,
		TakenAtField:  c.PostForm("taken_at"),
		DeviceID:      getDeviceID(c),
		ClientAssetID: c.PostForm("asset_id"),
		LocalAlbumRaw: c.PostForm("local_albums"),
		OwnerUserID:   h.uploadOwner(c),
	})
	if photo == nil {
		c.JSON(status, errBody)
		return
	}
	c.JSON(http.StatusCreated, photo)
}

// uploadMeta carries the client-supplied metadata for a received upload,
// independent of whether it arrived as one multipart request or as a
// completed resumable session.
type uploadMeta struct {
	Filename    string
	ContentType string
	// TakenAtField is the client's capture instant, RFC 3339. Phones send
	// the photo library's creation date in UTC, an exact instant.
	TakenAtField string
	// TakenAtHint is a folder import's guess for a file holding no exact
	// time (importCaptureHint). Used only after every other source.
	TakenAtHint   *time.Time
	DeviceID      string
	ClientAssetID string
	LocalAlbumRaw string
	// Bulk marks a producer that can outrun the thumbnail worker (folder
	// import), so thumbnail jobs are submitted with backpressure, not dropped.
	Bulk bool
	// Account this photo belongs to. Producers set it from the request's
	// verified identity; a folder import belongs to the node's owner.
	OwnerUserID string
}

// persistUploadedPhoto runs the shared post-receive pipeline: checksum,
// device-scoped dedup, EXIF (images only), media normalization, storage,
// DB insert, album memberships, secondary copy and thumbnail enqueue.
// On failure it returns a nil photo with the HTTP status and error body.
func (h *PhotoHandler) persistUploadedPhoto(tempPath string, meta uploadMeta) (*model.Photo, int, gin.H) {
	checksum, size, err := checksumFile(tempPath)
	if err != nil {
		return nil, http.StatusInternalServerError, gin.H{"error": "checksum failed"}
	}

	localAlbums := parseLocalAlbumsForm(meta.LocalAlbumRaw, meta.DeviceID)
	existing, _ := h.db.CheckDuplicates(meta.OwnerUserID, []string{checksum})
	if len(existing) > 0 {
		return nil, http.StatusConflict, gin.H{"error": "duplicate photo", "checksum": checksum}
	}

	filename, ext, mimeType := normalizeUploadedMedia(meta.Filename, meta.ContentType, tempPath)

	// Extract EXIF for images only; scanning videos for JPEG markers would
	// read the whole (potentially multi-GB) file for nothing.
	exifData := &util.ExifData{}
	if strings.HasPrefix(mimeType, "image/") {
		exifFile, err := os.Open(tempPath)
		if err != nil {
			return nil, http.StatusInternalServerError, gin.H{"error": "read file failed"}
		}
		exifData = util.ExtractExif(exifFile)
		exifFile.Close()
	}

	home := h.homeZone()
	takenAt := resolveCaptureTime(exifData, meta.TakenAtField, meta.TakenAtHint, home)
	// originals/YYYY/MM follows the owner's calendar, not UTC's.
	var folderAt *time.Time
	if takenAt != nil {
		t := takenAt.In(home)
		folderAt = &t
	}

	// Generate ID and save
	id := uuid.New().String()
	originalFile, err := os.Open(tempPath)
	if err != nil {
		return nil, http.StatusInternalServerError, gin.H{"error": "read file failed"}
	}
	originalPath, err := h.store.SaveOriginal(id, ext, folderAt, originalFile)
	originalFile.Close()
	if err != nil {
		if st := storageStateAfterWriteFailure(err); st != "" {
			return nil, http.StatusServiceUnavailable, storageRefusalBody(st)
		}
		return nil, http.StatusInternalServerError, gin.H{"error": "save failed"}
	}

	photo := &model.Photo{
		ID:            id,
		Filename:      filename,
		MimeType:      mimeType,
		Size:          size,
		Width:         exifData.Width,
		Height:        exifData.Height,
		TakenAt:       takenAt,
		Checksum:      checksum,
		DeviceID:      meta.DeviceID,
		ClientAssetID: meta.ClientAssetID,
		Latitude:      exifData.Latitude,
		Longitude:     exifData.Longitude,
		OwnerUserID:   meta.OwnerUserID,
	}

	if err := h.db.CreatePhoto(photo); err != nil {
		os.Remove(originalPath)
		return nil, http.StatusInternalServerError, gin.H{"error": "db insert failed"}
	}
	if err := h.db.SaveLocalAlbumMemberships(meta.DeviceID, photo.ID, meta.ClientAssetID, localAlbums); err != nil {
		os.Remove(originalPath)
		_ = h.db.DeletePhoto(photo.ID)
		return nil, http.StatusInternalServerError, gin.H{"error": "album metadata insert failed"}
	}

	// Copy to secondary backup if enabled
	go h.store.CopyToSecondary(id, ext, folderAt)

	// Trigger thumbnail generation for images and videos (video posters are
	// extracted from the first frame on macOS nodes).
	if h.thumbWorker != nil &&
		(strings.HasPrefix(mimeType, "image/") || strings.HasPrefix(mimeType, "video/")) {
		job := thumbnail.Job{PhotoID: id, OriginalPath: originalPath}
		if h.transcoder != nil && strings.HasPrefix(mimeType, "video/") {
			// A playback rendition so this video can stream over the relay.
			h.transcoder.Enqueue(
				transcode.Job{PhotoID: id, OriginalPath: originalPath})
		}
		if meta.Bulk {
			// A folder import produces items far faster than they can be
			// rendered; block so the queue applies backpressure rather than
			// dropping most of the batch.
			h.thumbWorker.EnqueueWait(job)
		} else {
			h.thumbWorker.Enqueue(job)
		}
	}

	// Speech-to-text so AI tools can find what was said. A Live Photo's motion
	// clip ("<asset>#live") is a second of ambient sound, not worth a pass.
	if h.transcriber != nil && strings.HasPrefix(mimeType, "video/") &&
		!strings.HasSuffix(meta.ClientAssetID, "#live") {
		if !h.transcriber.Enqueue(transcribe.Job{Kind: model.TranscriptVideo, ID: id}) {
			log.Printf("transcribe: queue full, %s %s left for the next backfill", model.TranscriptVideo, id)
		}
	}

	return photo, http.StatusCreated, nil
}

// resolveCaptureTime picks a photo's capture instant, most trustworthy
// source first, and returns it in UTC:
//
//  1. an exact instant in the file (EXIF offset tag, maker note, GPS time);
//  2. the client's instant (a phone's photo library creation date);
//  3. the file's own clock, its zone unknown, read in the home zone;
//  4. a folder import's hint (movie header, filename date, mtime).
//
// Nil when none is known.
func resolveCaptureTime(ex *util.ExifData, client string, hint *time.Time, home *time.Location) *time.Time {
	utc := func(t time.Time) *time.Time {
		u := t.UTC()
		return &u
	}
	if ex != nil && ex.TakenAt != nil {
		return utc(*ex.TakenAt)
	}
	if client != "" {
		// RFC3339Nano also reads Dart's toIso8601String() with its .000Z.
		if t, err := time.Parse(time.RFC3339Nano, client); err == nil {
			return utc(t)
		}
	}
	if ex != nil && ex.TakenWall != nil {
		return utc(util.WallIn(*ex.TakenWall, home))
	}
	if hint != nil {
		return utc(*hint)
	}
	return nil
}

// homeZone is the owner's home zone setting, Asia/Shanghai when unset.
func (h *PhotoHandler) homeZone() *time.Location {
	if h.cfg == nil {
		return config.DefaultHomeLocation()
	}
	return h.cfg.HomeLocation()
}

func saveUploadToTemp(r io.Reader) (string, error) {
	f, err := os.CreateTemp("", "rwc-upload-*")
	if err != nil {
		return "", err
	}
	path := f.Name()
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}

func checksumFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}

func normalizeUploadedMedia(filename, uploadedContentType, path string) (string, string, string) {
	filename = strings.TrimSpace(filename)
	if filename != "" {
		filename = filepath.Base(filename)
	}
	ext := strings.ToLower(filepath.Ext(filename))

	detectedType := ""
	detectedExt := ""
	if detected, err := mimetype.DetectFile(path); err == nil && detected != nil {
		detectedType = detected.String()
		detectedExt = detected.Extension()
	}

	if ext == "" || ext == ".bin" {
		if detectedExt != "" {
			ext = detectedExt
		}
	}
	if ext == "" {
		ext = extensionForContentType(uploadedContentType)
	}
	if ext == "" {
		ext = ".bin"
	}

	mimeType := detectedType
	if isGenericContentType(mimeType) {
		mimeType = mime.TypeByExtension(ext)
	}
	if isGenericContentType(mimeType) && !isGenericContentType(uploadedContentType) {
		mimeType = uploadedContentType
	}
	if isGenericContentType(mimeType) {
		mimeType = "application/octet-stream"
	}

	if filename == "" {
		filename = "upload" + ext
	} else if strings.ToLower(filepath.Ext(filename)) == "" || strings.ToLower(filepath.Ext(filename)) == ".bin" {
		filename = strings.TrimSuffix(filename, filepath.Ext(filename)) + ext
	}
	return filename, ext, mimeType
}

func extensionForContentType(contentType string) string {
	if isGenericContentType(contentType) {
		return ""
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = contentType
	}
	exts, err := mime.ExtensionsByType(mediaType)
	if err != nil || len(exts) == 0 {
		return ""
	}
	return exts[0]
}

func isGenericContentType(contentType string) bool {
	contentType = strings.TrimSpace(strings.ToLower(contentType))
	return contentType == "" || contentType == "application/octet-stream" || strings.HasPrefix(contentType, "application/octet-stream;")
}

func parseLocalAlbumsForm(raw, deviceID string) []model.LocalAlbum {
	if raw == "" {
		return nil
	}
	var incoming []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(raw), &incoming); err != nil {
		return nil
	}
	albums := make([]model.LocalAlbum, 0, len(incoming))
	for _, item := range incoming {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = "未命名相册"
		}
		albums = append(albums, model.LocalAlbum{
			DeviceID: deviceID,
			LocalID:  id,
			Name:     name,
		})
	}
	return albums
}

func (h *PhotoHandler) CheckDuplicates(c *gin.Context) {
	var req struct {
		Checksums []string `json:"checksums"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}

	existing, err := h.db.CheckDuplicates(h.uploadOwner(c), req.Checksums)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "check failed"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"existing": existing})
}

func (h *PhotoHandler) List(c *gin.Context) {
	limit := 50
	if l := c.Query("limit"); l != "" {
		if v, err := strconv.Atoi(l); err == nil && v > 0 && v <= 200 {
			limit = v
		}
	}

	before := pageCursor(c)

	// scope: mine (default for mobile), all (default for desktop)
	scope := c.DefaultQuery("scope", "")
	deviceID := getDeviceID(c)

	var photos []*model.Photo
	var err error
	// Which account's photos this list shows; "" is the whole library
	// (the owner's ?view=all).
	owner := listScope(c, h.nodeUserID())

	// The 「显示共享给我的照片」 switch: photos in albums shared with this
	// account join its own on the timeline.
	withShared := c.Query("include_shared") == "1" && c.Query("device_id") == ""

	if filterDevice := c.Query("device_id"); filterDevice != "" {
		// Explicit device picker (desktop "电脑导入" etc). Filtering has to happen
		// here: the client only holds a page at a time, so filtering client-side
		// hides every match that falls outside the newest page.
		photos, err = h.db.ListPhotosForDevice(owner, filterDevice, before, limit)
	} else if withShared {
		photos, err = h.db.ListPhotosWithShared(owner, before, limit)
	} else if scope == "all" || isDesktop(c) {
		// Desktop or explicit "all" — show everything
		photos, err = h.db.ListPhotos(owner, before, limit)
	} else {
		// Mobile default — show only own photos + legacy (empty device_id)
		photos, err = h.db.ListPhotosByDevice(owner, deviceID, before, limit)
	}

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "list failed"})
		return
	}

	if photos == nil {
		photos = []*model.Photo{}
	}

	var nextCursor, nextBeforeID string
	if len(photos) == limit {
		last := photos[len(photos)-1]
		t := last.CreatedAt
		if last.TakenAt != nil {
			t = *last.TakenAt
		}
		nextCursor, nextBeforeID = nextPageCursor(t, last.ID)
	}

	// Tell the client which stills can animate, so a Live Photo plays instead of
	// sitting there as a still.
	if err := h.db.AttachLiveMotion(photos); err != nil {
		log.Printf("attach live motion: %v", err)
	}
	attachOwnerNames(h.db, photos, ownScope(c, h.nodeUserID()))
	// And which stills are one of a burst, so runs stored in full collapse
	// into one tile the way the phone collapses its own.
	if err := h.db.AttachBursts(photos); err != nil {
		log.Printf("attach bursts: %v", err)
	}

	// Library size for the current view, so the client can show a real total
	// instead of however many rows this page happened to carry.
	var total int
	if withShared {
		total, err = h.db.CountPhotosWithShared(owner)
	} else {
		total, err = h.db.CountPhotos(owner, c.Query("device_id"))
	}
	if err != nil {
		total = len(photos)
	}

	c.JSON(http.StatusOK, gin.H{
		"photos":         photos,
		"next_cursor":    nextCursor,
		"next_before_id": nextBeforeID,
		"total":          total,
	})
}

// pageCursor reads the cursor of a paged listing: before, the time the
// previous page ended at, and before_id, the id of the photo it ended on.
// Clients that predate before_id send the time alone. nil when there is no
// usable before, which asks for the first page.
func pageCursor(c *gin.Context) *database.PageCursor {
	b := c.Query("before")
	if b == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, b)
	if err != nil {
		return nil
	}
	return &database.PageCursor{Before: t, BeforeID: c.Query("before_id")}
}

// nextPageCursor is next_cursor and next_before_id for the page after one
// that ended on the photo id, at time at. The time goes to the nanosecond:
// the next query compares it exactly, and one rounded down to the second
// would sort below the photo it came from.
func nextPageCursor(at time.Time, id string) (string, string) {
	return at.UTC().Format(time.RFC3339Nano), id
}

func (h *PhotoHandler) BackedUpAssets(c *gin.Context) {
	ids, err := h.db.ListBackedUpAssetIDs(ownScope(c, h.nodeUserID()))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "list backed up assets failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"asset_ids": ids})
}

func (h *PhotoHandler) Get(c *gin.Context) {
	photo, err := h.db.GetPhoto(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "get failed"})
		return
	}
	if photo == nil || !h.maySee(c, photo) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	c.JSON(http.StatusOK, photo)
}

func (h *PhotoHandler) Original(c *gin.Context) {
	photo, err := h.db.GetPhoto(c.Param("id"))
	if err != nil || photo == nil || !h.maySee(c, photo) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}

	if refuseIfDriveUnusable(c) {
		return
	}
	ext := filepath.Ext(photo.Filename)
	path, err := h.store.OriginalPath(photo.ID, ext)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "file not found"})
		return
	}

	c.Header("Content-Type", photo.MimeType)
	c.Header("Content-Disposition", "inline; filename=\""+photo.Filename+"\"")
	c.File(path)
}

func (h *PhotoHandler) Thumb(c *gin.Context) {
	size, ok := thumbTier(c.Param("size"))
	if !ok || c.Param("size") == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid size"})
		return
	}

	photo, err := h.db.GetPhoto(c.Param("id"))
	if err != nil || photo == nil || !h.maySee(c, photo) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}

	if refuseIfDriveUnusable(c) {
		return
	}
	path := h.store.ThumbnailPath(photo.ID, size)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		// Thumbnail file missing — try to regenerate from original
		ext := filepath.Ext(photo.Filename)
		if origPath, err := h.store.OriginalPath(photo.ID, ext); err == nil {
			h.thumbWorker.Enqueue(thumbnail.Job{
				PhotoID:      photo.ID,
				OriginalPath: origPath,
			})
			c.JSON(http.StatusAccepted, gin.H{"status": "generating"})
			return
		}
		// Original also missing — orphan record
		c.JSON(http.StatusNotFound, gin.H{"error": "thumbnail not found"})
		return
	}

	c.Header("Content-Type", "image/jpeg")
	c.Header("Cache-Control", "public, max-age=31536000, immutable")
	c.File(path)
}

func (h *PhotoHandler) Delete(c *gin.Context) {
	photo, err := h.db.GetPhoto(c.Param("id"))
	if err != nil || photo == nil || !h.maySee(c, photo) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}

	// Being shown a photo through an album is no right to delete its
	// original: a user deletes only their own.
	if scope := photoScope(c, h.nodeUserID()); scope != "" && photo.OwnerUserID != scope {
		c.JSON(http.StatusForbidden, gin.H{"error": "not your photo"})
		return
	}

	// Permission: only owner or desktop can delete
	deviceID := getDeviceID(c)
	if !isDesktop(c) && photo.DeviceID != "" && photo.DeviceID != deviceID {
		c.JSON(http.StatusForbidden, gin.H{"error": "not your photo"})
		return
	}

	ext := filepath.Ext(photo.Filename)
	h.store.DeleteAll(photo.ID, ext)

	if err := h.db.DeletePhoto(photo.ID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "delete failed"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"deleted": photo.ID})
}

// nodeUserID is the account this node is bound to, or "" when unbound.
func (h *PhotoHandler) nodeUserID() string {
	if h.cfg == nil {
		return ""
	}
	return h.cfg.UserID
}

// uploadOwner is the account a newly stored photo belongs to.
//
// The uploader's own account when the request carried one, so another user's
// backup lands in their own space. Otherwise the node's owner: that covers the
// desktop app, folder imports, and any client from before tokens were sent —
// all of which are the owner acting on their own machine.
func (h *PhotoHandler) uploadOwner(c *gin.Context) string {
	if uid := authUserID(c); uid != "" {
		return uid
	}
	return h.nodeUserID()
}

// maySee reports whether this request may touch a particular photo.
//
// Callers answer a refusal with 404 rather than 403: whether a photo exists on
// someone else's account is itself not this account's business.
func (h *PhotoHandler) maySee(c *gin.Context, photo *model.Photo) bool {
	owner := photoScope(c, h.nodeUserID())
	if owner == "" || photo.OwnerUserID == owner {
		return true
	}
	// Not theirs — but a shared album may still reach it. Only asked once the
	// cheap check has failed, so the common path costs no query.
	visible, err := h.db.VisibleIDs(owner, []string{photo.ID})
	return err == nil && visible[photo.ID]
}

// Play streams a video in a form that can actually be watched remotely.
//
// Originals are kept untouched for backup, which makes them a poor streaming
// source: multi-gigabyte, and often with the index at the end of the file so a
// player must fetch everything before it can start. When a playback rendition
// exists this serves that instead; otherwise it falls back to the original so
// playback still works, just slowly.
func (h *PhotoHandler) Play(c *gin.Context) {
	photo, err := h.db.GetPhoto(c.Param("id"))
	if err != nil || photo == nil || !h.maySee(c, photo) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	if refuseIfDriveUnusable(c) {
		return
	}

	if h.transcoder != nil && h.transcoder.Ready(photo.ID) {
		// Tells the client it is watching the lighter rendition, and lets
		// http.ServeFile handle range requests for seeking.
		c.Header("X-Playback-Source", "rendition")
		c.Header("Content-Type", "video/mp4")
		c.File(h.transcoder.Path(photo.ID))
		return
	}

	// Not transcoded (yet, or at all): queue it so the next attempt is fast.
	if h.transcoder != nil && strings.HasPrefix(photo.MimeType, "video/") {
		if path, err := h.store.OriginalPath(
			photo.ID, filepath.Ext(photo.Filename)); err == nil {
			h.transcoder.Enqueue(transcode.Job{PhotoID: photo.ID, OriginalPath: path})
		}
	}
	c.Header("X-Playback-Source", "original")
	h.Original(c)
}
