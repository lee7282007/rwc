//go:build !lite

package api

import (
	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/pluginhost"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/thumbnail"
	"github.com/lee7282007/rwc/server/transcode"
	"github.com/lee7282007/rwc/server/transcribe"
)

func SetupRouter(db *database.DB, store *storage.Storage, thumbWorker *thumbnail.Worker, transcoder *transcode.Worker, transcriber *transcribe.Worker, cfg *config.Config, verifier *auth.Verifier, people *personal.Store) *gin.Engine {
	r := gin.Default()

	// CORS for Flutter app
	r.Use(func(c *gin.Context) {
		c.Header("Access-Control-Allow-Origin", "*")
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Content-Type, X-Device-ID, Authorization")
		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(204)
			return
		}
		c.Next()
	})

	// Setup page (static QR placeholder — kept for legacy browser access)
	setup := &SetupHandler{db: db, store: store, cfg: cfg}
	r.GET("/", setup.Page)
	r.GET("/qr.png", setup.QRCode)
	r.GET("/qr.json", setup.QRPayload)

	ph := &PhotoHandler{db: db, store: store, thumbWorker: thumbWorker, transcoder: transcoder, transcriber: transcriber, cfg: cfg}
	dh := NewDeviceHandler(db, cfg.RegistryURL, cfg.UserID, cfg.NodeID)
	authStats := NewAuthStats()
	sh := &SystemHandler{db: db, store: store, thumbWorker: thumbWorker, servicePort: cfg.Port, authStats: authStats, ownerID: cfg.UserID}
	ch := &ConfigHandler{cfg: cfg, store: store}
	ah := &AlbumHandler{db: db, cfg: cfg}
	rh := &RecordingHandler{db: db, store: store, cfg: cfg, transcriber: transcriber}
	plh := NewPluginHandler(db, cfg, store)

	api := r.Group("/api")
	api.Use(DeviceIdentity())
	// Shadow mode: records which account each request belongs to but blocks
	// nothing, so client coverage can be confirmed before enforcement.
	api.Use(ShadowAuth(verifier, authStats, db))
	// Requests through the public relay always need a credential (background
	// upload routes excepted for now — see relayUploadGrace). Everything else
	// is opt-in via RWC_ENFORCE_AUTH; until it is switched on, the line
	// above only observes LAN, P2P and desktop traffic.
	api.Use(RequireAuth(EnforcementEnabled()))
	// Cap relay uploads (X-Relay:1) so one node can't saturate the VPS relay;
	// LAN-direct and P2P uploads carry no marker and run at full speed.
	api.Use(RelayRateLimit(relayUploadBytesPerSec))
	// Only this node's users: a 任我存 account is not enough, and neither is
	// having been a user once.
	api.Use(RequireNodeUser(db, cfg))
	// What changes the node itself is the 管理员's, not every user's.
	admin := AdminOnly(cfg)
	uh := &UsersHandler{db: db, cfg: cfg}
	{
		api.POST("/photos/upload", ph.Upload)
		api.POST("/photos/resumable/init", ph.ResumableInit)
		api.GET("/photos/resumable/:id", ph.ResumableStatus)
		api.PUT("/photos/resumable/:id", ph.ResumableAppend)
		api.POST("/photos/resumable/:id/complete", ph.ResumableComplete)
		api.POST("/photos/check-duplicates", ph.CheckDuplicates)
		api.POST("/import", admin, ph.StartImport)
		api.GET("/import/status", admin, ph.ImportStatus)
		api.GET("/photos", ph.List)
		api.GET("/photos/places", ph.Places)
		api.GET("/photos/in-bounds", ph.PhotosInBounds)
		api.GET("/photos/backed-up-assets", ph.BackedUpAssets)
		api.GET("/photos/:id", ph.Get)
		api.GET("/photos/:id/original", ph.Original)
		api.GET("/photos/:id/play", ph.Play)
		api.GET("/photos/:id/thumb/:size", ph.Thumb)
		// One request for a screenful of grid tiles — see thumb_batch.go for
		// why per-tile fetches are unusable over the relay.
		api.POST("/photos/thumbs", ph.ThumbBatch)
		api.DELETE("/photos/:id", ph.Delete)

		// Meeting recordings: filed by title and date under 录音/, never in
		// the photo library. Chunks go through /photos/resumable/:id above.
		api.POST("/recordings/upload/init", rh.UploadInit)
		api.POST("/recordings/upload/:id/complete", rh.UploadComplete)
		api.GET("/recordings", rh.List)
		api.PATCH("/recordings/:id", rh.Rename)
		api.GET("/recordings/:id/file", rh.File)

		// The 备忘录's /api/memos and /api/memo-workers are the 备忘录
		// plugin's (MemoRoutes), mounted with the plugins below.

		// 文档区: the owner's finished documents (see documents_handler.go).
		if Documents != nil {
			registerDocumentRoutes(api, Documents, db, cfg)
		}
		// 素材区: pictures, videos and sounds used for making things (see
		// materials_handler.go).
		if Materials != nil {
			registerMaterialRoutes(api, Materials, MaterialMedia, db, cfg)
		}

		// 应用: web apps that can take a phone tab; AI tools write them over MCP.
		registerAppRoutes(api, &AppsHandler{db: db, cfg: cfg})

		// Phone calendar and contacts: a manifest of keys and fingerprints,
		// then the changed items in batches of 500.
		if people != nil {
			peh := &PersonalHandler{people: people, cfg: cfg}
			syncBody := decodeSyncBody(syncMaxWireBytes, syncMaxPlainBytes)
			api.POST("/calendar/manifest", syncBody, peh.CalendarManifest)
			api.POST("/calendar/items", syncBody, peh.CalendarItems)
			api.POST("/contacts/manifest", syncBody, peh.ContactsManifest)
			api.POST("/contacts/items", syncBody, peh.ContactsItems)
		}

		api.POST("/devices/register", dh.Register)
		api.GET("/devices", dh.List)
		api.GET("/devices/:id", dh.Get)
		api.DELETE("/devices/:id", dh.Delete)
		api.PUT("/devices/:id/heartbeat", dh.Heartbeat)

		api.GET("/system/status", sh.Status)
		api.GET("/network/status", sh.NetworkStatus)
		api.GET("/network/logs", admin, sh.NetworkLogs)
		api.GET("/network/peers", admin, sh.PeerStatus)
		api.POST("/system/cleanup", admin, sh.CleanupOrphans)
		api.GET("/system/auth-status", admin, sh.AuthStatus)
		// Who uses this node. Under /system, which the relay forwards.
		api.GET("/system/users", uh.List)
		api.POST("/system/users/sync", admin, uh.Sync)

		// 电脑上的 AI (/api/agents) is the 电脑上的 AI plugin's: its routes
		// are mounted with the plugins below (AgentsRoutes).

		api.GET("/config", ch.Get)
		api.PUT("/config", admin, ch.Update)

		// Shared albums
		api.POST("/albums", ah.Create)
		api.GET("/albums", ah.List)
		api.GET("/albums/:id", ah.Get)
		api.PUT("/albums/:id", ah.Update)
		api.DELETE("/albums/:id", ah.Delete)
		api.POST("/albums/:id/photos", ah.AddPhotos)
		api.DELETE("/albums/:id/photos/:photo_id", ah.RemovePhoto)
		// Stage 4: an album's member list is what lets a photo cross an
		// account boundary.
		api.GET("/albums/:id/members", ah.ListMembers)
		api.POST("/albums/:id/members", ah.AddMember)
		api.DELETE("/albums/:id/members/:user_id", ah.RemoveMember)

		registerMeshRoutes(api, cfg)

		// 调度助手: the phone's conversation with the model that hands work
		// to the AI on the account's hosts.
		registerHostProxyRoutes(api, cfg)

		// Built-in plugins (设置 › 插件): their list and switches, and each
		// one's routes under /api/x/<id>/.
		if h := pluginhost.Global(); h != nil {
			h.Mount(api, LocalOnly(cfg))
		}

		// Plugin management routes (no plugin auth — called by desktop app directly)
		pluginMgmt := api.Group("/plugins", admin)
		{
			pluginMgmt.GET("", plh.ListPlugins)
			pluginMgmt.POST("", plh.InstallPlugin)
			pluginMgmt.PUT("/:id/status", plh.SetPluginStatus)
			pluginMgmt.DELETE("/:id", plh.UninstallPlugin)
			pluginMgmt.POST("/:id/token", plh.IssueToken)
		}

		// Plugin SDK routes — called by plugin web UIs with Plugin Token
		pluginSDK := api.Group("/plugin")
		pluginSDK.Use(plh.pluginAuth())
		{
			pluginSDK.GET("/user", plh.GetUser)
			pluginSDK.GET("/photos", plh.ListPhotos)
			pluginSDK.GET("/photos/:id/file", plh.GetPhotoFile)
			pluginSDK.GET("/albums", plh.ListAlbums)
			pluginSDK.POST("/tasks", plh.CreateTask)
			pluginSDK.GET("/tasks/:id", plh.GetTaskStatus)
			pluginSDK.PUT("/tasks/:id", plh.UpdateTask)
			pluginSDK.POST("/credits/spend", plh.SpendCredits)
		}
	}

	return r
}
