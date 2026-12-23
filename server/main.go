//go:build !lite

package main

import (
	"context"
	"fmt"
	"github.com/lee7282007/rwc/server/auth"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	// The phone calendar's IANA zones (Asia/Shanghai) must load on a node
	// with no system zoneinfo, such as a Windows PC. Go reads the system
	// copy first, so this is used only where that is missing.
	_ "time/tzdata"

	"github.com/lee7282007/rwc/server/api"
	"github.com/lee7282007/rwc/server/applog"
	"github.com/lee7282007/rwc/server/burst"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/materials"
	"github.com/lee7282007/rwc/server/mcp"
	"github.com/lee7282007/rwc/server/p2p"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/pluginhost"
	mcpplugin "github.com/lee7282007/rwc/server/plugins/mcp"
	"github.com/lee7282007/rwc/server/registry"
	"github.com/lee7282007/rwc/server/remotebackup"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/thumbnail"
	"github.com/lee7282007/rwc/server/transcode"
	"github.com/lee7282007/rwc/server/transcribe"
	"github.com/lee7282007/rwc/server/util"
)

func main() {
	// 主机互联's commands (ssh's ProxyCommand, a server with no desktop)
	// are not the node: they run and exit here.
	if code, ok := runSubcommand(os.Args[1:]); ok {
		os.Exit(code)
	}

	// On Windows, detect system proxy and set HTTP_PROXY env var.
	// The Go process can't reach the VPS directly (firewall/routing),
	// so all HTTP traffic must go through Clash proxy.
	ensureHTTPProxy()

	cfg := config.Load()

	// Before anything else can fail: a stop has to leave a record.
	if closeLogs, err := applog.Setup(applog.Dir(cfg.StateDir())); err != nil {
		log.Printf("WARNING: logging to disk unavailable: %v", err)
	} else {
		defer closeLogs()
	}

	log.Printf("RWC Server starting (pid %d)...", os.Getpid())
	// Started by the desktop app: stop with it, even when it is killed or
	// crashes and can't stop the node itself.
	appGone := watchApp(os.Args[1:])
	log.Printf("Data directory: %s", cfg.DataDir)
	log.Printf("Port: %d", cfg.Port)
	log.Printf("Instance ID: %s", cfg.InstanceID)
	log.Printf("Node ID: %s", cfg.NodeID)

	// Initialize database
	db, err := database.Open(cfg.StateDir())
	if err != nil {
		log.Fatalf("Failed to open database: %v", err)
	}
	defer db.Close()

	// Phone calendar and contacts live in the main database too.
	people, err := openPersonal(db, cfg)
	if err != nil {
		log.Fatalf("Failed to open calendar and contacts tables: %v", err)
	}

	// Initialize storage
	store, err := storage.New(cfg.DataDir)
	if err != nil {
		log.Fatalf("Failed to initialize storage: %v", err)
	}
	if !store.Available() {
		log.Printf("WARNING: storage root %q is unavailable (drive not mounted?); uploads disabled until reachable", cfg.DataDir)
	}

	// Initialize secondary backup from config
	store.SetProjectsDir(cfg.ProjectsDir)
	store.SetSecondaryTrees(cfg.SecondaryBackupTrees)
	if cfg.SecondaryBackupDir != "" {
		store.SetSecondaryBackup(cfg.SecondaryBackupDir, cfg.SecondaryBackupEnabled, cfg.SecondaryBackupMode)
		if cfg.SecondaryBackupEnabled {
			log.Printf("Secondary backup enabled: %s (mode=%s)", cfg.SecondaryBackupDir, cfg.SecondaryBackupMode)
		}
	}
	// Watch the data drive and the secondary folder from now on (移动硬盘状态提醒):
	// the failure hooks must be in place before any snapshot or mirror work.
	startStorageHealth(context.Background(), store, cfg.AutoRemountDriveEnabled, nil)
	// The mirror copies each snapshot and WeChat media file as it is written,
	// and syncs in full only at startup, to catch up, and once a night (idle
	// mode); its worker runs in both modes.
	connectMirror(cfg, store)
	store.StartSecondaryIdleWorker()

	// Copy the main database (photo info, albums, transcripts, calendar and
	// contacts) to <data_dir>/databases/ so the data location holds it all.
	snapCtx, stopSnap := context.WithCancel(context.Background())
	defer stopSnap()
	mainSnap := startMainDBSnapshot(snapCtx, cfg, db)
	// What the user says about people (names, 称呼, merges, face marks) is
	// copied soon after each edit, not at the next hourly pass.
	people.SetOnPeopleChange(mainSnap.Soon)

	// Clear partial uploads nothing else would ever remove: sessions whose
	// file is already backed up (often under an older device id) and ones no
	// phone has touched for 30 days. First pass 2 minutes in, then every 6 h.
	stagingCtx, stopStaging := context.WithCancel(context.Background())
	defer stopStaging()
	api.StartStagingJanitor(stagingCtx, db, store)

	// Everything stored before multi-account existed belongs to the account this
	// node is bound to. Idempotent, so it no-ops once settled.
	if n, err := db.AssignMissingOwners(cfg.UserID); err != nil {
		log.Printf("assign photo owners: %v", err)
	} else if n > 0 {
		log.Printf("claimed %d unowned photos for account %s", n, cfg.UserID)
	}
	// Same for albums made before they had an owner, which also seeds the member
	// row they need to stay visible. Idempotent.
	if err := db.ClaimUnownedAlbums(cfg.UserID); err != nil {
		log.Printf("assign album owners: %v", err)
	}
	// The 全员相册, once the node has a second user. Idempotent.
	if _, err := db.EnsureAllUsersAlbum(cfg.UserID); err != nil {
		log.Printf("all-users album: %v", err)
	}

	// Who uses this node follows the registry's roster: names for the
	// interface, and a removed user's access ends here too.
	go api.KeepNodeUsersSynced(stagingCtx, db, cfg)

	// Start thumbnail worker
	thumbWorker := thumbnail.NewWorker(store, db, 1000)
	// Burst grouping over the stored library, fed by each new thumbnail.
	bursts := burst.NewIndexer(db, store)
	thumbWorker.AfterProcess = bursts.Enqueue
	thumbWorker.Start()
	go bursts.Backfill()

	// Backfill thumbnails for items uploaded before thumbnail support covered
	// their type (notably videos). Runs in the background so startup is not
	// blocked; the worker queue drops jobs when full and picks them up on the
	// next boot.
	go backfillThumbnails(db, store, thumbWorker)

	// Verifies account tokens against the registry, with caching so a photo
	// grid doesn't cause one round trip per thumbnail, and an offline grace so
	// a library on this Mac stays reachable when the registry is down.
	tokenVerifier := auth.NewFromRegistry(registry.NewClient(cfg.RegistryURL))

	// Setup HTTP server FIRST so Flutter can detect it quickly
	// Playback renditions for video: originals are the wrong thing to stream.
	transcoder := transcode.NewWorker(cfg.DataDir, 500, nil)
	if transcoder != nil {
		transcoder.Start()
		go backfillPlaybackRenditions(db, store, transcoder)
	}

	// Speech-to-text for videos and recordings, when whisper and its models
	// are installed; otherwise backup runs exactly as before.
	var transcriber *transcribe.Worker
	asrTools, asrMissing := transcribe.Find(cfg.TranscribeModelPath(), cfg.TranscribeVADModelPath())
	if len(asrMissing) > 0 {
		log.Printf("transcribe: 语音转写未启用：缺少 %s", strings.Join(asrMissing, "、"))
	} else {
		// The 录音转写 plugin starts it and runs the backfill.
		transcriber = transcribe.NewWorker(db, store, asrTools, 500)
		// Voice input in an AI conversation on the phone.
		api.DictateNow = func(ctx context.Context, path string) (string, error) {
			return transcribe.Quick(ctx, asrTools, path)
		}
	}

	// 人物识别, 微信, 时间线 and MCP are plugins (step 5); they start with
	// the others, once the photo library's index is up (below).
	parts := newLocalParts(cfg, db, store, people, transcriber)
	// 文档区: one store for the API, its upkeep and 文档检索.
	docs := newDocumentStore(db, store)
	api.Documents = docs
	parts.docs = docs
	// 素材区: one store for the API, its upkeep and the AI tools.
	mats := newMaterialStore(cfg, db, store)
	matMedia := materials.NewMedia(mats)
	api.Materials, api.MaterialMedia = mats, matMedia
	plugins := newPluginHost(cfg, db, transcriber, asrMissing, parts)
	pluginhost.SetGlobal(plugins)
	router := api.SetupRouter(db, store, thumbWorker, transcoder, transcriber, cfg, tokenVerifier, people)

	addr := fmt.Sprintf("0.0.0.0:%d", cfg.Port)
	url := fmt.Sprintf("http://localhost:%d", cfg.Port)
	log.Printf("Listening on %s", addr)

	// Auto-open browser (skip if --no-browser flag is set)
	if !hasFlag("--no-browser") {
		go openBrowser(url)
	}

	// Start LAN listener
	lanListener, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("Failed to listen on %s: %v", addr, err)
	}

	lanServer := &http.Server{Handler: router}

	// 主机互联: this computer's place in the account's private network.
	startMesh(cfg)
	// Register this storage node with the registry in the background.
	// After startMesh: whether it may serve the relay depends on its role there.
	go func() {
		if cfg.RegistryURL != "" {
			registerStorageNode(cfg, db)
		}
	}()

	// Warn before the relay's certificate lapses: the desktop and the phone
	// read the check from /api/system/status.
	startRelayCertCheck(context.Background(), cfg, envMap())

	// The photo library's AI index (text in pictures, place names, AI albums)
	// and its workers; never blocks startup or backup.
	lib := startLibrary(context.Background(), cfg, db, store)
	defer lib.Stop()

	// 人物识别 opens first, on or off: switched off, what it found stays
	// readable (D11). Its plugin, 微信, 时间线 and the MCP server start with
	// the other plugins, after the loopback server is up. None of them
	// blocks startup or backup.
	parts.lib = lib
	parts.restartFaces()
	defer parts.stopAll()
	startOrientationRepair(context.Background(), db, store, thumbWorker, &parts.faces)
	mcpOff.Store(!cfg.PluginEnabled(mcpplugin.ID, true))
	stopLocal := startLocalServer(cfg, mcp.Media{DB: db, Store: store, Materials: mats, Transcriber: transcriber, Missing: asrMissing, Library: lib.service(), Personal: people,
		PeopleNow: parts.people, TimelineNow: parts.timelineTools}, parts.wechat, lib, &parts.faces)
	defer stopLocal()
	plugins.StartAll()
	startDocumentUpkeep(context.Background(), cfg, docs, parts.wechat)
	startMaterialUpkeep(context.Background(), cfg, mats, matMedia)
	// Claude Code opened here outside rwc syncs its project memory too.
	go setUpDirectSessionSync(cfg.Port)
	// ...and has rwc's MCP, without anyone setting it up.
	go keepClaudeMCP(cfg)

	// P2P responder: answer direct-connection offers from paired phones.
	if cfg.RegistryURL != "" {
		p2p.StartResponder(
			context.Background(),
			registry.NewClient(cfg.RegistryURL),
			cfg.NodeID,
			cfg.Port,
			registryHostname(cfg.RegistryURL),
		)
	}

	// Graceful shutdown
	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		reason, orphaned := waitForStop(sigCh, appGone)
		log.Printf("Shutting down: %s", reason)
		if orphaned {
			time.AfterFunc(orphanShutdownGrace, func() {
				log.Printf("Shutdown not finished after %s; exiting", orphanShutdownGrace)
				os.Exit(1)
			})
		}
		remotebackup.StopGlobal()
		plugins.StopAll()
		stopMesh()
		reportNodeUnavailable(cfg)
		lanServer.Shutdown(context.Background())
	}()

	log.Printf("Open %s in your browser", url)
	if err := lanServer.Serve(lanListener); err != nil && err != http.ErrServerClosed {
		log.Fatalf("Server failed: %v", err)
	}
}

// openPersonal opens the phone calendar and contacts store, which counts
// days in the node's home zone setting when the phone calendar names none.
func openPersonal(db *database.DB, cfg *config.Config) (*personal.Store, error) {
	people, err := personal.Open(db.SQL())
	if err != nil {
		return nil, err
	}
	people.SetHomeZone(cfg.HomeLocation)
	return people, nil
}

func registerStorageNode(cfg *config.Config, meta metaStore) {
	rc := registry.NewClient(cfg.RegistryURL)

	refreshRegistryTokens(cfg, rc)

	// Set access token on client if available
	if cfg.AccessToken != "" {
		rc.SetAccessToken(cfg.AccessToken)
	}

	// For server nodes, instance_id equals node_id (server IS the instance)
	hostname, _ := os.Hostname()
	api.AppendNetLog(fmt.Sprintf("Registering storage node: node=%s instance=%s host=%s os=%s",
		cfg.NodeID[:8], cfg.InstanceID[:8], hostname, runtime.GOOS))

	tunnelEnv := envMap()
	tunnelEnv["REGISTRY_URL"] = cfg.RegistryURL
	tunnelCfg := remotebackup.ConfigFromEnv(tunnelEnv, cfg.Port, cfg.MobileBackupEnabled)
	tunnel := remotebackup.NewManager(tunnelCfg)
	remotebackup.SetGlobal(tunnel)
	// The port phones are told: the relay's for the node that serves it, this
	// computer's own otherwise.
	portFor := func(role relayRole) int {
		if tunnelCfg.ShouldRun() && role == relayPrimary {
			return tunnelCfg.PublicPort
		}
		return cfg.Port
	}
	role := currentRelayRole(meta)
	servicePort := portFor(role)

	enroll := func() error {
		if cfg.AccessToken != "" {
			return rc.Enroll(cfg.NodeID, cfg.InstanceID, "server", hostname, runtime.GOOS, cfg.PairingSecret, servicePort, false)
		}
		api.AppendNetLog("No access token, using legacy node registration")
		return rc.EnrollLegacy(cfg.NodeID, cfg.InstanceID, "server", hostname, runtime.GOOS, cfg.PairingSecret, servicePort, false)
	}
	// Registration used to be tried once, and a failure left the node running
	// but never heartbeating or tunnelling — unreachable until restarted. At
	// login the network is often not up yet, so keep trying.
	for attempt := 0; ; attempt++ {
		err := enroll()
		if err == nil {
			break
		}
		wait := registrationBackoff(attempt)
		api.AppendNetLog(fmt.Sprintf("Node registration failed: %v", err))
		log.Printf("Registry: node registration failed (attempt %d), retrying in %s: %v", attempt+1, wait, err)
		time.Sleep(wait)
	}
	api.AppendNetLog("Node registered OK")
	log.Printf("Registry: node registered successfully")

	reportReachability(cfg, rc, tunnel, tunnelCfg, role)

	// The heartbeat runs on its own loop, so nothing the reachability report
	// does — starting the ssh tunnel, reporting addresses — can delay it.
	go func() {
		var health heartbeatTracker
		for {
			time.Sleep(60 * time.Second)
			if msg := health.observe(time.Now(), rc.Heartbeat(cfg.NodeID)); msg != "" {
				log.Print(msg)
				api.AppendNetLog(msg)
			}
		}
	}()
	go func() {
		for {
			if role == relayWait {
				time.Sleep(5 * time.Second)
			} else {
				time.Sleep(60 * time.Second)
			}
			now := currentRelayRole(meta)
			if now == relayWait && role == relayWait {
				continue
			}
			if now != role {
				log.Printf("relay: this node's role is now %s", now)
			}
			role = now
			// The 主节点 was moved: tell the registry the port that goes with it.
			if p := portFor(role); p != servicePort {
				old := servicePort
				servicePort = p
				if err := enroll(); err != nil {
					servicePort = old // tried again next round
					log.Printf("Registry: report the service port: %v", err)
				}
			}
			reportReachability(cfg, rc, tunnel, tunnelCfg, role)
		}
	}()

}

func reportReachability(cfg *config.Config, rc *registry.Client, tunnel *remotebackup.Manager, tunnelCfg remotebackup.Config, role relayRole) {
	if !cfg.MobileBackupEnabled {
		tunnel.Stop()
		api.SetNodeConnectionState("disabled", "")
		_ = rc.ReportBackupEnabled(cfg.NodeID, false)
		return
	}

	if tunnelCfg.ShouldRun() && role != relayPrimary {
		// Only the 主节点 may hold the relay's one port (relay_role.go). This
		// computer is still reachable on its own network.
		tunnel.Hold(role.String())
		nodeAddress := util.GetPreferredIP()
		api.SetNodeAddress(nodeAddress)
		api.SetNodeConnectionState("disabled", "")
		_ = rc.ReportAddress(cfg.NodeID, nodeAddress)
		_ = rc.ReportBackupEnabled(cfg.NodeID, false)
		return
	}

	if tunnelCfg.ShouldRun() {
		if err := tunnel.Start(); err != nil {
			api.SetNodeConnectionState("error", err.Error())
			api.AppendNetLog(fmt.Sprintf("Remote backup tunnel failed: %v", err))
			_ = rc.ReportBackupEnabled(cfg.NodeID, false)
			return
		}

		publicAddress, publicPort := tunnel.PublicEndpoint()
		api.SetNodeConnectionState("connected", "")
		api.SetNodeAddress(fmt.Sprintf("%s:%d", publicAddress, publicPort))
		if err := rc.ReportAddress(cfg.NodeID, publicAddress); err != nil {
			api.AppendNetLog(fmt.Sprintf("Report public node address failed: %v", err))
			log.Printf("Registry: failed to report public node address: %v", err)
			_ = rc.ReportBackupEnabled(cfg.NodeID, false)
			return
		}
		if err := rc.ReportBackupEnabled(cfg.NodeID, true); err != nil {
			api.AppendNetLog(fmt.Sprintf("Report backup enabled failed: %v", err))
			log.Printf("Registry: failed to report backup enabled: %v", err)
			return
		}
		api.AppendNetLog(fmt.Sprintf("Remote backup tunnel ready: %s:%d", publicAddress, publicPort))
		return
	}

	nodeAddress := util.GetPreferredIP()
	api.SetNodeAddress(nodeAddress)
	api.SetNodeConnectionState("disabled", "foreground app is not active")
	_ = rc.ReportAddress(cfg.NodeID, nodeAddress)
	_ = rc.ReportBackupEnabled(cfg.NodeID, false)
}

func reportNodeUnavailable(cfg *config.Config) {
	if cfg.RegistryURL == "" || cfg.NodeID == "" {
		return
	}
	rc := registry.NewClient(cfg.RegistryURL)
	if cfg.AccessToken != "" {
		rc.SetAccessToken(cfg.AccessToken)
	}
	_ = rc.ReportBackupEnabled(cfg.NodeID, false)
}

func envMap() map[string]string {
	env := map[string]string{}
	for _, kv := range os.Environ() {
		if i := strings.Index(kv, "="); i >= 0 {
			env[kv[:i]] = kv[i+1:]
		}
	}
	return env
}

type registryTokenRefresher interface {
	RefreshTokens(refreshToken string) (*registry.AuthResponse, error)
}

func refreshRegistryTokens(cfg *config.Config, rc registryTokenRefresher) {
	if cfg.RefreshToken == "" {
		return
	}

	api.AppendNetLog("Refreshing access token...")
	authResp, err := rc.RefreshTokens(cfg.RefreshToken)
	if err == nil {
		cfg.AccessToken = authResp.AccessToken
		cfg.RefreshToken = authResp.RefreshToken
		cfg.UserID = authResp.User.ID
		cfg.Save()
		api.AppendNetLog("Access token refreshed OK")
		return
	}

	if cfg.AccessToken != "" {
		api.AppendNetLog(fmt.Sprintf("Token refresh failed: %v (keeping existing access token)", err))
		return
	}

	api.AppendNetLog(fmt.Sprintf("Token refresh failed: %v (will try legacy registration)", err))
}

func hasFlag(flag string) bool {
	for _, arg := range os.Args[1:] {
		if arg == flag {
			return true
		}
	}
	return false
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	cmd.Start()
}

// backfillThumbnails enqueues every stored item that still lacks a thumbnail
// so pre-existing uploads (notably videos, which had no poster support) get
// one without needing a re-upload. Already-thumbnailed items are skipped.
func backfillThumbnails(db *database.DB, store *storage.Storage, worker *thumbnail.Worker) {
	photos, err := db.ListPhotosWithoutThumb()
	if err != nil {
		log.Printf("thumbnail backfill: list failed: %v", err)
		return
	}
	if len(photos) == 0 {
		return
	}
	log.Printf("thumbnail backfill: %d item(s) missing a thumbnail", len(photos))
	queued := 0
	for _, p := range photos {
		origPath, err := store.OriginalPath(p.ID, filepath.Ext(p.Filename))
		if err != nil {
			continue // original missing (orphan record) — nothing to render
		}
		if _, err := os.Stat(origPath); err != nil {
			continue
		}
		// Blocking send: a large import can leave far more than a queue's worth
		// of items missing thumbnails, and dropping them here would strand them.
		worker.EnqueueWait(thumbnail.Job{PhotoID: p.ID, OriginalPath: origPath})
		queued++
	}
	log.Printf("thumbnail backfill: enqueued %d job(s)", queued)
}

// orientationRepairDelay is how long after startup the preview orientation
// repair starts, clear of the startup backfills; orientationRepairGrace is
// how long it lets a face batch already reading an old preview finish
// (faces' batch run timeout is 10 minutes). Vars so tests can shorten them.
var (
	orientationRepairDelay = 2 * time.Minute
	orientationRepairGrace = 15 * time.Minute
)

// startOrientationRepair remakes, once and in the background, the previews
// made before the pipeline turned originals by their orientation, and has
// those photos' faces read again (thumbnail.OrientationRepair). Its progress
// is kept in the main database, so a restart resumes it and, once done, it
// never runs again.
func startOrientationRepair(ctx context.Context, db *database.DB, store *storage.Storage, worker *thumbnail.Worker, faceRT facesSource) {
	r := &thumbnail.OrientationRepair{
		DB:       db,
		Files:    store,
		Enqueue:  worker.EnqueueWait,
		Redetect: func(ids []string) (int, error) { return facesNow(faceRT).redetect(ids) },
		Delay:    orientationRepairDelay,
		Pause:    20 * time.Millisecond,
		Retry:    10 * time.Minute,
		Grace:    orientationRepairGrace,
	}
	go r.Run(ctx)
}

// registryHostname extracts the host of the registry URL; the embedded
// STUN service listens on the same machine (UDP 3478).
func registryHostname(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return "registry.example.com"
	}
	return u.Hostname()
}

// renditionQueue is the part of the transcode worker the backfill uses.
type renditionQueue interface {
	Ready(photoID string) bool
	EnqueueWait(job transcode.Job)
}

// backfillPlaybackRenditions gives already-stored videos a streamable version.
// Runs in the background at low priority: the library keeps working throughout,
// videos just stream the original until their rendition lands. It pages by
// id, never by capture time, so it visits every video once however taken_at
// is stored (see database.ListPhotosAfterID).
func backfillPlaybackRenditions(db *database.DB, store *storage.Storage, w renditionQueue) {
	const page = 200
	queued := 0
	for after := ""; ; {
		batch, err := db.ListPhotosAfterID(after, page)
		if err != nil {
			log.Printf("transcode: listing videos for playback renditions: %v", err)
			break
		}
		for _, p := range batch {
			if !strings.HasPrefix(p.MimeType, "video/") || w.Ready(p.ID) {
				continue
			}
			path, err := store.OriginalPath(p.ID, filepath.Ext(p.Filename))
			if err != nil {
				continue
			}
			// Blocks when the queue is full so nothing is dropped.
			w.EnqueueWait(transcode.Job{PhotoID: p.ID, OriginalPath: path})
			queued++
		}
		if len(batch) < page {
			break
		}
		after = batch[len(batch)-1].ID
	}
	if queued > 0 {
		log.Printf("transcode: finished queueing %d videos for playback renditions", queued)
	}
}
