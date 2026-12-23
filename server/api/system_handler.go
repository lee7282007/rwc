//go:build !lite

package api

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/p2p"
	"github.com/lee7282007/rwc/server/relaycert"
	"github.com/lee7282007/rwc/server/remotebackup"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/storagehealth"
	"github.com/lee7282007/rwc/server/thumbnail"
	"github.com/lee7282007/rwc/server/util"
)

func statFile(path string) (os.FileInfo, error) { return os.Stat(path) }

var startTime = time.Now()

type SystemHandler struct {
	db          *database.DB
	store       *storage.Storage
	thumbWorker *thumbnail.Worker
	servicePort int
	authStats   *AuthStats
	ownerID     string // the node's account
}

func (h *SystemHandler) Status(c *gin.Context) {
	photoCount, _ := h.db.PhotoCount()
	videoCount, _ := h.db.VideoCount()
	// statfs of a stuck drive never returns, and the desktop polls this.
	var total, used, free uint64
	if storagehealth.Usable() {
		total, used, free, _ = h.store.DiskUsage()
	}

	uptime := time.Since(startTime)
	uptimeStr := fmt.Sprintf("%dd %dh %dm",
		int(uptime.Hours())/24,
		int(uptime.Hours())%24,
		int(uptime.Minutes())%60,
	)

	// A public route: the drive's state goes out as categories and numbers
	// only, never a path.
	drive := storagehealth.Current()
	c.JSON(http.StatusOK, &model.SystemStatus{
		DiskTotal:        total,
		DiskUsed:         used,
		DiskFree:         free,
		PhotoCount:       photoCount,
		VideoCount:       videoCount,
		ThumbQueue:       h.thumbWorker.QueueLen(),
		Uptime:           uptimeStr,
		StorageAvailable: h.store.Available() && !storagehealth.Blocking(drive.State),
		// Read with the rest because the desktop and the phone already poll
		// this; it is the public relay's certificate, nothing private.
		RelayCert: relaycert.Current(),
		// 移动硬盘状态提醒.
		Storage: drive,
	})
}

// NetworkStatus returns the server's node address, connection state, and paired devices.
func (h *SystemHandler) NetworkStatus(c *gin.Context) {
	devices, _ := h.db.ListDevices()
	if devices == nil || photoScope(c, h.ownerID) != "" {
		// Other people's devices are the 管理员's to see.
		devices = []*model.Device{}
	}

	state, lastError := GetNodeConnectionState()
	c.JSON(http.StatusOK, gin.H{
		"node_address": GetNodeAddress(),
		// The node's LAN IP, so a phone on the same Wi-Fi can upload straight to
		// it (fast, and works from the iOS background session) instead of going
		// out through the relay and back. Empty/loopback means no LAN address.
		"lan_address": util.GetPreferredIP(),
		// The node's actual LAN listen port, so the phone builds
		// http://<lan_address>:<service_port> — not the relay's external port.
		"service_port":     h.servicePort,
		"connection_state": state,
		"last_error":       lastError,
		"remote_backup":    remotebackup.GlobalStatus(),
		"p2p":              p2p.Status(),
		"paired_devices":   devices,
	})
}

// NetworkLogs returns the recent network connection log entries.
func (h *SystemHandler) NetworkLogs(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"logs": GetNetLogs(),
	})
}

// CleanupOrphans removes database records whose original files are missing from disk,
// and re-enqueues thumbnail generation for files that exist but have no thumbnails.
func (h *SystemHandler) CleanupOrphans(c *gin.Context) {
	// Only with the drive known fine: with it gone every original looks
	// missing, and this would delete every record.
	if st := storagehealth.Current().State; st != storagehealth.StateOK && st != storagehealth.StateLowSpace {
		refuseStorage(c, st, nil)
		return
	}
	photos, err := h.db.ListAllPhotos()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var removed, requeued int
	for _, p := range photos {
		ext := filepath.Ext(p.Filename)
		origPath, err := h.store.OriginalPath(p.ID, ext)
		if err != nil {
			// Original file missing — remove orphan record
			if delErr := h.db.DeletePhoto(p.ID); delErr == nil {
				removed++
			}
			continue
		}

		// Original exists but no thumbnail — re-enqueue
		thumbPath := h.store.ThumbnailPath(p.ID, "thumb")
		if _, statErr := statFile(thumbPath); statErr != nil {
			h.thumbWorker.Enqueue(thumbnail.Job{
				PhotoID:      p.ID,
				OriginalPath: origPath,
			})
			requeued++
		}
	}

	log.Printf("Cleanup: removed %d orphan records, re-enqueued %d thumbnails", removed, requeued)
	c.JSON(http.StatusOK, gin.H{
		"total":    len(photos),
		"removed":  removed,
		"requeued": requeued,
	})
}

// PeerStatus is kept for API compatibility with older desktop screens.
func (h *SystemHandler) PeerStatus(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"peers": []map[string]any{},
	})
}
