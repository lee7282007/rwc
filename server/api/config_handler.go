//go:build !lite

package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/pluginhost"
	"github.com/lee7282007/rwc/server/registry"
	"github.com/lee7282007/rwc/server/remotebackup"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/storagehealth"
	"github.com/lee7282007/rwc/server/wechat"
)

type ConfigHandler struct {
	cfg   *config.Config
	store *storage.Storage
}

func (h *ConfigHandler) Get(c *gin.Context) {
	v := h.view()
	if photoScope(c, h.cfg.UserID) != "" {
		// Another user's app needs to know the node and its clock, not where
		// on the owner's disks things are.
		v = gin.H{
			"node_id":                v["node_id"],
			"mobile_backup_enabled":  v["mobile_backup_enabled"],
			"home_time_zone":         v["home_time_zone"],
			"home_time_zone_offsets": v["home_time_zone_offsets"],
		}
	}
	c.JSON(http.StatusOK, v)
}

// Home zone offsets are tabulated over this span: older and newer capture
// times than these are not expected.
var (
	zoneTableFrom = time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
	zoneTableTo   = time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
)

// view is the config as GET and PUT return it. home_time_zone_offsets is
// the home zone as a table of [start, offset] pairs (config.ZoneOffsets),
// so the desktop app, which has no zone database, can show capture times in
// the home zone.
func (h *ConfigHandler) view() gin.H {
	_, _, syncing, mode := h.store.SecondaryStatus()
	home := h.cfg.HomeLocation()
	return gin.H{
		// The node's registry id: the desktop app asks the registry for
		// this node's users (用户管理) by it.
		"node_id":                  h.cfg.NodeID,
		"data_dir":                 h.cfg.DataDir,
		"port":                     h.cfg.Port,
		"mobile_backup_enabled":    h.cfg.MobileBackupEnabled,
		"remote_backup":            remotebackup.GlobalStatus(),
		"secondary_backup_dir":     h.cfg.SecondaryBackupDir,
		"secondary_backup_enabled": h.cfg.SecondaryBackupEnabled,
		"secondary_backup_mode":    mode,
		"secondary_backup_syncing": syncing,
		// What the secondary backup keeps, and what it can keep (choice order).
		"secondary_backup_trees":        h.store.SecondaryTrees(),
		"secondary_backup_tree_choices": storage.SecondaryTreeChoices,
		"wechat_sync_enabled":           h.cfg.WechatSyncOn(),
		"wechat_data_dir":               h.cfg.WechatDataDir,
		"projects_dir":                  h.cfg.ProjectsDir,
		"project_root":                  h.cfg.ProjectRoot(),
		"face_recognition_enabled":      h.cfg.FaceRecognitionEnabled(),
		"auto_remount_drive":            h.cfg.AutoRemountDriveEnabled(),
		"home_time_zone":                home.String(),
		"home_time_zone_offsets":        config.ZoneOffsets(home, zoneTableFrom, zoneTableTo),
	}
}

func (h *ConfigHandler) Update(c *gin.Context) {
	var req struct {
		DataDir                *string   `json:"data_dir"`
		MobileBackupEnabled    *bool     `json:"mobile_backup_enabled"`
		SecondaryBackupDir     *string   `json:"secondary_backup_dir"`
		SecondaryBackupEnabled *bool     `json:"secondary_backup_enabled"`
		SecondaryBackupMode    *string   `json:"secondary_backup_mode"`
		SecondaryBackupTrees   *[]string `json:"secondary_backup_trees"`
		WechatSyncEnabled      *bool     `json:"wechat_sync_enabled"`
		WechatDataDir          *string   `json:"wechat_data_dir"`
		ProjectsDir            *string   `json:"projects_dir"`
		FaceRecognitionEnabled *bool     `json:"face_recognition_enabled"`
		HomeTimeZone           *string   `json:"home_time_zone"`
		AutoRemountDrive       *bool     `json:"auto_remount_drive"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	// Checked before anything is applied, so a bad zone changes nothing.
	if req.HomeTimeZone != nil && *req.HomeTimeZone != "" {
		if _, ok := config.LoadHomeZone(*req.HomeTimeZone); !ok {
			c.JSON(http.StatusBadRequest, gin.H{"error": "unknown time zone"})
			return
		}
	}

	// Also checked before anything is applied: a folder without WeChat's
	// files would silently turn WeChat sync off at the next start.
	if req.WechatDataDir != nil && *req.WechatDataDir != "" {
		home, err := os.UserHomeDir()
		if err == nil {
			_, err = wechat.FindAccountAt(home, *req.WechatDataDir)
		}
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "no WeChat data in that folder"})
			return
		}
	}

	// Checked before anything is applied too: at least one known tree.
	if req.SecondaryBackupTrees != nil {
		if len(*req.SecondaryBackupTrees) == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "二级备份至少要选一项内容"})
			return
		}
		for _, t := range *req.SecondaryBackupTrees {
			if !storage.ValidSecondaryTree(t) {
				c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("unknown secondary backup tree %q", t)})
				return
			}
		}
	}

	// Checked before anything is applied too.
	if req.ProjectsDir != nil && *req.ProjectsDir != "" {
		dir := filepath.Clean(*req.ProjectsDir)
		if !filepath.IsAbs(dir) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "projects_dir must be an absolute path"})
			return
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("cannot create projects dir: %v", err)})
			return
		}
		*req.ProjectsDir = dir
	}

	if req.DataDir != nil {
		prev := h.cfg.DataDir
		h.cfg.DataDir = *req.DataDir
		// Update storage path so DiskUsage() reports the new location
		if err := h.store.UpdateDataDir(*req.DataDir); err != nil {
			// The store keeps the old folder; so does the config.
			h.cfg.DataDir = prev
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to initialize new directory"})
			return
		}
	}
	if req.SecondaryBackupDir != nil {
		dir := *req.SecondaryBackupDir
		if dir != "" {
			// Validate: the folder must exist or be creatable. Its trees are
			// made as they are first copied (what is kept is a choice now).
			if err := os.MkdirAll(dir, 0755); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("cannot create secondary dir: %v", err)})
				return
			}
		}
		h.cfg.SecondaryBackupDir = dir
	}
	if req.SecondaryBackupEnabled != nil {
		h.cfg.SecondaryBackupEnabled = *req.SecondaryBackupEnabled
	}
	if req.SecondaryBackupMode != nil {
		h.cfg.SecondaryBackupMode = *req.SecondaryBackupMode
	}
	if req.SecondaryBackupTrees != nil {
		h.store.SetSecondaryTrees(*req.SecondaryBackupTrees)
		h.cfg.SecondaryBackupTrees = h.store.SecondaryTrees()
	}
	if req.MobileBackupEnabled != nil {
		h.cfg.MobileBackupEnabled = *req.MobileBackupEnabled
	}
	if req.WechatSyncEnabled != nil {
		h.cfg.WechatSyncEnabled = *req.WechatSyncEnabled
		h.cfg.SetPluginEnabled("wechat", *req.WechatSyncEnabled)
	}
	if req.WechatDataDir != nil {
		// Read once at node start: the desktop restarts the node after a change.
		dir := *req.WechatDataDir
		if dir != "" {
			dir = filepath.Clean(dir)
		}
		h.cfg.WechatDataDir = dir
	}
	if req.ProjectsDir != nil {
		// The 项目名册 sync reads it once at node start: the desktop
		// restarts the node after a change.
		h.cfg.ProjectsDir = *req.ProjectsDir
		// The secondary backup's projects choice follows it at once.
		h.store.SetProjectsDir(h.cfg.ProjectsDir)
	}
	if req.FaceRecognitionEnabled != nil {
		// Read once at node start: the desktop restarts the node after a toggle.
		h.cfg.FaceRecognitionOff = !*req.FaceRecognitionEnabled
		h.cfg.SetPluginEnabled("faces", *req.FaceRecognitionEnabled)
	}
	if req.AutoRemountDrive != nil {
		// Read at every look at the drive: takes effect at once.
		h.cfg.SetAutoRemountDrive(*req.AutoRemountDrive)
	}
	if req.HomeTimeZone != nil {
		if err := h.cfg.SetHomeTimeZone(*req.HomeTimeZone); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "unknown time zone"})
			return
		}
	}

	// Update storage layer with secondary backup config
	h.store.SetSecondaryBackup(h.cfg.SecondaryBackupDir, h.cfg.SecondaryBackupEnabled, h.cfg.SecondaryBackupMode)
	// A changed data or secondary folder is looked at at once (移动硬盘状态提醒).
	storagehealth.CheckSoon()

	// If secondary backup was just enabled, or what it keeps changed, trigger a
	// full sync in background
	justOn := req.SecondaryBackupEnabled != nil && *req.SecondaryBackupEnabled
	treesChanged := req.SecondaryBackupTrees != nil && h.cfg.SecondaryBackupEnabled
	if (justOn || treesChanged) && h.cfg.SecondaryBackupDir != "" {
		go h.store.SyncToSecondary()
	}

	if err := h.cfg.Save(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save config"})
		return
	}
	if req.MobileBackupEnabled != nil {
		go reportMobileBackupEnabled(h.cfg)
	}
	// 微信 and 人物识别 are plugins now (step 5): a toggle here is theirs,
	// and applies at once.
	if g := pluginhost.Global(); g != nil {
		if req.WechatSyncEnabled != nil {
			_ = g.SetEnabled("wechat", *req.WechatSyncEnabled)
		}
		if req.FaceRecognitionEnabled != nil {
			_ = g.SetEnabled("faces", *req.FaceRecognitionEnabled)
		}
	}

	c.JSON(http.StatusOK, h.view())
}

func reportMobileBackupEnabled(cfg *config.Config) {
	if cfg.RegistryURL == "" || cfg.NodeID == "" {
		return
	}
	rc := registry.NewClient(cfg.RegistryURL)
	if cfg.AccessToken != "" {
		rc.SetAccessToken(cfg.AccessToken)
	}
	status := remotebackup.GlobalStatus()
	_ = rc.ReportBackupEnabled(cfg.NodeID, cfg.MobileBackupEnabled && status.Running)
}
