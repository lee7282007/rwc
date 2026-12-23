//go:build !lite

package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storagehealth"
	"github.com/lee7282007/rwc/server/util"
)

// importDeviceID attributes locally-imported files to a single synthetic
// "device" so they show up in the timeline distinctly from phone backups.
const importDeviceID = "local-import"

// importProgress tracks the one-at-a-time local import job.
type importProgress struct {
	mu       sync.Mutex
	running  bool
	path     string
	total    int
	imported int
	skipped  int
	failed   int
	current  string
	done     bool
	errMsg   string
	// storageState is the blocking drive state an import stopped on; "" when
	// it did not stop for the drive (移动硬盘状态提醒).
	storageState string
}

var gImport importProgress

func (p *importProgress) snapshot() gin.H {
	p.mu.Lock()
	defer p.mu.Unlock()
	return gin.H{
		"running":  p.running,
		"path":     p.path,
		"total":    p.total,
		"imported": p.imported,
		"skipped":  p.skipped,
		"failed":   p.failed,
		"current":  p.current,
		"done":     p.done,
		"error":    p.errMsg,
		// The drive state the import stopped on, or "" (移动硬盘状态提醒).
		"storage_state": p.storageState,
	}
}

// takenAtFromFilename recovers the capture time a filename encodes, read in
// the owner's home zone, or nil when there is nothing trustworthy to read.
// Files copied off an old drive usually have a useless mtime (the copy time),
// but exports keep the real date in the name, as a wall clock where the shot
// was taken; that is the home zone, not the Mac's.
func takenAtFromFilename(name string, home *time.Location) *time.Time {
	wall, ok := util.FilenameWall(name)
	if !ok {
		return nil
	}
	t := util.WallIn(wall, home)
	return &t
}

// importCaptureHint is a folder import's guess at when a file was taken, for
// when the file holds no exact time (EXIF still wins over it). A video's
// movie header is UTC; a filename date beats the mtime, because copying a
// folder off an old drive rewrites mtimes to the copy date, which would pile
// the whole library onto a single day.
func importCaptureHint(path string, home *time.Location) *time.Time {
	named := takenAtFromFilename(filepath.Base(path), home)
	if hasMovieHeader(path) {
		if mv, ok := util.VideoCreationTime(path); ok && plausibleVideoTime(mv, named) {
			return &mv
		}
	}
	if named != nil {
		return named
	}
	if fi, err := os.Stat(path); err == nil {
		t := fi.ModTime()
		return &t
	}
	return nil
}

// hasMovieHeader reports a QuickTime-family file, which records a creation
// time in its movie header.
func hasMovieHeader(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mov", ".mp4", ".m4v", ".3gp", ".3gpp":
		return true
	}
	return false
}

// plausibleVideoTime rejects a movie header time from a camera whose clock
// was never set: before 1980, in the future, or more than 15 hours (more than
// any zone offset) from the date in the filename.
func plausibleVideoTime(mv time.Time, named *time.Time) bool {
	if mv.Year() < 1980 || mv.After(time.Now().Add(24*time.Hour)) {
		return false
	}
	return named == nil || mv.Sub(*named).Abs() <= 15*time.Hour
}

func isImportableMedia(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg", ".png", ".heic", ".heif", ".webp", ".gif",
		".tiff", ".tif", ".bmp",
		".mov", ".mp4", ".m4v", ".3gp", ".3gpp", ".avi", ".mkv", ".webm", ".hevc":
		return true
	}
	return false
}

// StartImport kicks off a background import of every media file under the given
// local directory. Files are copied into the library (originals stay put),
// deduplicated by checksum, thumbnailed, and (idle-)mirrored to the secondary.
func (h *PhotoHandler) StartImport(c *gin.Context) {
	if refuseIfStorageBlocked(c, h.store) {
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Path) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "path required"})
		return
	}
	info, err := os.Stat(req.Path)
	if err != nil || !info.IsDir() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "path is not a readable directory"})
		return
	}

	gImport.mu.Lock()
	if gImport.running {
		gImport.mu.Unlock()
		c.JSON(http.StatusConflict, gin.H{"error": "an import is already running"})
		return
	}
	// Reset the counters field by field. Assigning a fresh importProgress here
	// would swap out the mutex we are holding, and unlocking the replacement
	// is an unrecoverable runtime fatal that takes the whole node down.
	gImport.running, gImport.path = true, req.Path
	gImport.total, gImport.imported, gImport.skipped, gImport.failed = 0, 0, 0, 0
	gImport.current, gImport.done, gImport.errMsg, gImport.storageState = "", false, "", ""
	gImport.mu.Unlock()

	// Ensure the synthetic import device exists (upsert).
	_ = h.db.CreateDevice(&model.Device{ID: importDeviceID, Name: "电脑导入", Platform: "desktop"})

	go h.runImport(req.Path)
	c.JSON(http.StatusAccepted, gin.H{"started": true})
}

// ImportStatus reports progress of the current/last import.
func (h *PhotoHandler) ImportStatus(c *gin.Context) {
	c.JSON(http.StatusOK, gImport.snapshot())
}

func (h *PhotoHandler) runImport(root string) {
	defer func() {
		gImport.mu.Lock()
		gImport.running = false
		gImport.done = true
		gImport.current = ""
		gImport.mu.Unlock()
	}()

	var files []string
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		if isImportableMedia(path) {
			files = append(files, path)
		}
		return nil
	})

	gImport.mu.Lock()
	gImport.total = len(files)
	gImport.mu.Unlock()

	// stop ends the import because the data drive cannot take files now;
	// the files not attempted are not counted as failed.
	stop := func(state string) {
		gImport.mu.Lock()
		gImport.storageState, gImport.errMsg = state, storageRefusalText(state)
		gImport.mu.Unlock()
	}
	for _, path := range files {
		if st := blockedStorageState(h.store); st != "" {
			stop(st)
			return
		}
		gImport.mu.Lock()
		gImport.current = filepath.Base(path)
		gImport.mu.Unlock()

		_, status, body := h.persistUploadedPhoto(path, uploadMeta{
			Filename:    filepath.Base(path),
			TakenAtHint: importCaptureHint(path, h.homeZone()),
			DeviceID:    importDeviceID,
			Bulk:        true,
			// A folder on the node's own disk: the owner's photos.
			OwnerUserID: h.nodeUserID(),
		})
		if status == http.StatusServiceUnavailable {
			if st, _ := body["state"].(string); storagehealth.Blocking(st) {
				stop(st)
				return
			}
			// low_space: this file does not fit; it counts as failed below.
		}

		gImport.mu.Lock()
		switch status {
		case http.StatusCreated:
			gImport.imported++
		case http.StatusConflict:
			gImport.skipped++
		default:
			gImport.failed++
		}
		gImport.mu.Unlock()
	}
}
