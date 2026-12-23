//go:build !lite

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/lee7282007/rwc/server/api"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/mcp"
	"github.com/lee7282007/rwc/server/plugin"
	"github.com/lee7282007/rwc/server/storagehealth"
	"github.com/lee7282007/rwc/server/transcribe"
	"github.com/lee7282007/rwc/server/wechat"
)

// wechatRuntime is the running WeChat chat-history sync.
type wechatRuntime struct {
	store  *wechat.Store
	syncer *wechat.Syncer
	media  *wechat.MediaImporter
	// snapshot copies the chat store to the media volume; nil when media
	// import is off.
	snapshot *wechat.Snapshotter
	// ocrReady says whether image text recognition runs (media import on and
	// rwc-vision found); asrReady whether voice and video transcription
	// runs (media import on and whisper, ffmpeg and the models found).
	ocrReady, asrReady bool
	// mediaRoot is where media copies live ("" when media import is off);
	// self is the account's folder name.
	mediaRoot, self string
	stop            func()
}

// wechatHolder hands the WeChat runtime to the loopback server once WeChat
// has started. Starting can take a while: macOS may first ask the user to
// let the node read WeChat's folder, and nothing else may wait on that.
//
// 微信聊天记录 is a plugin (step 5): off, the holder answers as if WeChat
// were not there, and its routes are 404.
type wechatHolder struct {
	done atomic.Bool
	off  atomic.Bool
	gen  atomic.Uint64 // a start under way is stale once this moves on
	wc   atomic.Pointer[wechatRuntime]
}

// enabled reports that WeChat is switched on.
func (h *wechatHolder) enabled() bool { return h != nil && !h.off.Load() }

// set records the started runtime, or nil when WeChat could not start.
func (h *wechatHolder) set(wc *wechatRuntime) {
	h.wc.Store(wc)
	h.done.Store(true)
}

// get returns the runtime; nil while starting, after a failed start, or on a
// nil holder (WeChat sync off).
func (h *wechatHolder) get() *wechatRuntime {
	if !h.enabled() {
		return nil
	}
	return h.wc.Load()
}

// starting reports that WeChat is on but has not finished starting.
func (h *wechatHolder) starting() bool {
	return h.enabled() && !h.done.Load()
}

// Stop is safe on a nil runtime (WeChat sync off).
func (w *wechatRuntime) Stop() {
	if w != nil && w.stop != nil {
		w.stop()
	}
}

// startWechat brings up WeChat chat-history sync when the feature is enabled.
// It never blocks startup or affects photo backup: any failure (no WeChat
// installed, no keys yet) is logged and it returns nil.
// libraryBusy reports the photo library's transcription queue length, so
// WeChat transcription gives way to it; it may be nil.
func startWechat(ctx context.Context, cfg *config.Config, libraryBusy func() int) *wechatRuntime {
	if !cfg.WechatSyncOn() {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		log.Printf("wechat: cannot resolve home dir: %v", err)
		return nil
	}
	var acct *wechat.Account
	if cfg.WechatDataDir != "" {
		// The owner moved WeChat's files and picked the folder: only it counts.
		acct, err = wechat.FindAccountAt(home, cfg.WechatDataDir)
	} else {
		acct, err = wechat.FindAccount(home)
	}
	if err != nil {
		where := cfg.WechatDataDir
		if where == "" {
			where = "the default location"
		}
		log.Printf("wechat: %v in %s (sync stays off until WeChat data is found)", err, where)
		return nil
	}
	store, err := wechat.OpenStore(cfg.StateDir())
	if err != nil {
		log.Printf("wechat: open store: %v", err)
		return nil
	}
	if err := store.SetSelf(acct.WxID); err != nil {
		log.Printf("wechat: self account: %v", err)
	}
	tmpDir := filepath.Join(cfg.StateDir(), "wechat-tmp")
	_ = os.RemoveAll(tmpDir) // clear any leftover plaintext from a previous run

	syncer := wechat.NewSyncer(store, acct, tmpDir)
	if isWechatMediaDataDirExternal(cfg.DataDir) {
		syncer.SetMirrorDir(wechatMirrorDir(cfg.DataDir))
	}
	syncCtx, cancel := context.WithCancel(ctx)
	go syncer.RunWatching(syncCtx, time.Second, 1500*time.Millisecond, 5*time.Second, wechatSyncEvery)
	var mediaImporter *wechat.MediaImporter
	var snapshot *wechat.Snapshotter
	ocrReady, asrReady := false, false
	mediaRoot := ""
	if isWechatMediaDataDirExternal(cfg.DataDir) {
		mediaImporter = wechat.NewMediaImporter(store, acct, cfg.DataDir)
		// Plaintext copies of the voice databases stay on this disk, never on
		// the removable, mirrored media volume; cleared above at startup.
		mediaImporter.SetVoiceTempDir(filepath.Join(tmpDir, "voice"))
		mediaRoot = filepath.Join(cfg.DataDir, "wechat-media")
		go mediaImporter.Run(syncCtx, 3*time.Minute)
		snapshot = wechat.NewSnapshotter(store, cfg.DataDir, 10*time.Minute)
		go snapshot.Run(syncCtx, time.Minute)
		if bin := wechat.FindVisionTool(); bin != "" {
			go wechat.NewOCRWorker(store, cfg.DataDir, wechat.VisionTool{Bin: bin}).Run(syncCtx, 3*time.Minute)
			ocrReady = true
		} else {
			log.Printf("wechat: image text recognition off: rwc-vision not found")
		}
		if tools, missing := transcribe.Find(cfg.TranscribeModelPath(), cfg.TranscribeVADModelPath()); len(missing) == 0 {
			go wechat.NewTranscribeWorker(store, cfg.DataDir, tools, libraryBusy).Run(syncCtx, 3*time.Minute)
			asrReady = true
		} else {
			log.Printf("wechat: voice and video transcription off: missing %s", strings.Join(missing, "、"))
		}
	} else {
		log.Printf("wechat: media import is disabled because data_dir is not an external volume")
	}
	log.Printf("wechat: sync on")
	return &wechatRuntime{store: store, syncer: syncer, media: mediaImporter,
		snapshot: snapshot, ocrReady: ocrReady, asrReady: asrReady, mediaRoot: mediaRoot, self: acct.WxID,
		stop: func() { cancel(); store.Close() }}
}

// wechatSyncEvery is the longest gap between passes. New messages are read
// within about two seconds anyway: the sync looks at the databases' change
// stamps every second and reads them once WeChat stops writing
// (Syncer.RunWatching); each pass decrypts only the changed pages
// (wechat/mirror.go).
const wechatSyncEvery = 30 * time.Second

// wechatMirrorDir is where the decrypted copies of WeChat's databases are
// kept between passes: wechat-cache on the data disk, owner-only. It is not
// one of the trees the secondary backup copies. While the disk is away it
// returns "" (the sync then decrypts into its temporary folder); it never
// creates the data folder itself, which on an unmounted volume would land on
// the boot disk.
func wechatMirrorDir(dataDir string) func() string {
	return func() string {
		if !storagehealth.Usable() {
			return ""
		}
		if fi, err := os.Stat(dataDir); err != nil || !fi.IsDir() {
			return ""
		}
		dir := filepath.Join(dataDir, "wechat-cache")
		if err := os.Mkdir(dir, 0o700); err != nil && !os.IsExist(err) {
			return ""
		}
		return dir
	}
}

// startLocalServer serves MCP (always), the WeChat management endpoints
// (when WeChat sync runs) and the 人物 endpoints (when the face index is
// open) on the loopback port. Failure to listen is logged and never blocks
// startup.
func startLocalServer(cfg *config.Config, media mcp.Media, wc *wechatHolder, lib *libraryRuntime, faceRT facesSource) (stop func()) {
	srv := newLocalServer(cfg, media, wc, lib, faceRT)
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", wechat.LocalPort))
	if err != nil {
		log.Printf("local: cannot listen on loopback %d: %v", wechat.LocalPort, err)
		return func() {}
	}
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("local: server stopped: %v", err)
		}
	}()
	log.Printf("local: MCP on 127.0.0.1:%d (wechat %v, transcription %v, library %v, faces %v)",
		wechat.LocalPort, wc != nil, media.Transcriber != nil, lib != nil, faceRT != nil)
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
}

// newLocalServer builds the loopback HTTP server. Every route is guarded to
// loopback callers; /mcp additionally requires a plugin token.
func newLocalServer(cfg *config.Config, media mcp.Media, holder *wechatHolder, lib *libraryRuntime, faceRT facesSource) *http.Server {
	deps := mcp.Deps{Media: media, Secret: pluginSecret(cfg), Home: cfg.HomeLocation, Forward: api.MCPForwarder(cfg)}
	if holder != nil {
		deps.WechatNow = func() mcp.WechatState {
			wc := holder.get()
			if wc == nil {
				return mcp.WechatState{Starting: holder.starting()}
			}
			return mcp.WechatState{Store: wc.store, MediaRoot: wc.mediaRoot, Self: wc.self}
		}
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", mcpGate(mcp.NewHandler(deps)))
	mcpConfig := loopbackOnly(func(w http.ResponseWriter, r *http.Request) {
		cfgText, err := mcpConfigJSON(cfg)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"config": cfgText})
	})
	mux.HandleFunc("/mcp-config", mcpConfig)
	mux.HandleFunc("/wechat/mcp-config", mcpConfig) // desktop builds before 2026-09-28 ask here
	mux.HandleFunc("/library/status", loopbackOnly(func(w http.ResponseWriter, r *http.Request) {
		// The data drive's state goes last, once (移动硬盘状态提醒).
		writeJSON(w, withStorageWaiting(withTimelineStatus(withFacesStatus(lib.status(), facesNow(faceRT)), timelineOf(media)), storagehealth.Current()))
	}))
	if holder != nil {
		mux.HandleFunc("/wechat/status", loopbackOnly(func(w http.ResponseWriter, r *http.Request) {
			if !holder.enabled() {
				http.NotFound(w, r)
				return
			}
			wc := holder.get()
			if wc == nil {
				writeJSON(w, wechatNotRunning(holder))
				return
			}
			writeJSON(w, withBackupSummary(statusPayload(wc.store, wc.syncer, wc.media), wc))
		}))
		mux.HandleFunc("/wechat/sync", loopbackOnly(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if !holder.enabled() {
				http.NotFound(w, r)
				return
			}
			wc := holder.get()
			if wc == nil {
				writeJSON(w, wechatNotRunning(holder))
				return
			}
			if _, err := wc.syncer.SyncOnce(r.Context()); err != nil {
				writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			writeJSON(w, withBackupSummary(statusPayload(wc.store, wc.syncer, wc.media), wc))
		}))
	}
	addPeopleRoutesFor(mux, faceRT)
	return &http.Server{Handler: hostGuard(mux)}
}

// hostGuard blocks cross-site and DNS-rebinding requests before they reach any
// route: a browser page that gets a victim's machine to hit this loopback port
// still sends the Host of whatever origin it targeted and, being a browser,
// always sets Origin. Neither the desktop app (Dio) nor Claude Code's HTTP MCP
// client ever sends Origin, and both address us by our own loopback host.
func hostGuard(next http.Handler) http.Handler {
	allowedHosts := map[string]bool{
		fmt.Sprintf("127.0.0.1:%d", wechat.LocalPort): true,
		fmt.Sprintf("localhost:%d", wechat.LocalPort): true,
		fmt.Sprintf("[::1]:%d", wechat.LocalPort):     true,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowedHosts[r.Host] || r.Header.Get("Origin") != "" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// newWechatLocalServer is the server with WeChat on and no media library,
// as the WeChat tests use it.
func newWechatLocalServer(cfg *config.Config, store *wechat.Store, syncer *wechat.Syncer, importers ...*wechat.MediaImporter) *http.Server {
	var media *wechat.MediaImporter
	if len(importers) > 0 {
		media = importers[0]
	}
	holder := &wechatHolder{}
	holder.set(&wechatRuntime{store: store, syncer: syncer, media: media})
	return newLocalServer(cfg, mcp.Media{}, holder, nil, nil)
}

// wechatNotRunning is the status while WeChat is starting, or after it could
// not start.
func wechatNotRunning(h *wechatHolder) map[string]any {
	if h.starting() {
		return map[string]any{"enabled": true, "starting": true, "last_run_at": 0, "errors": nil}
	}
	return map[string]any{"enabled": true, "last_run_at": 0, "errors": []string{"微信数据未找到或无法打开，详见节点日志"}}
}

// isWechatMediaDataDirExternal keeps potentially large WeChat media copies off
// the Mac's internal disk. This desktop integration only accepts mounted macOS
// volumes; a missing drive fails the import instead of falling back locally.
func isWechatMediaDataDirExternal(dataDir string) bool {
	clean := filepath.Clean(dataDir)
	return clean != "/Volumes" && strings.HasPrefix(clean, "/Volumes/")
}

// libraryQueueLen lets WeChat transcription give way to the photo library's
// transcription queue; nil when the library has no transcriber.
func libraryQueueLen(w *transcribe.Worker) func() int {
	if w == nil {
		return nil
	}
	return w.QueueLen
}

// pluginSecret is the signing secret shared with plugin tokens.
func pluginSecret(cfg *config.Config) string { return cfg.PairingSecret + ":plugin" }

func statusPayload(store *wechat.Store, syncer *wechat.Syncer, importers ...*wechat.MediaImporter) map[string]any {
	rep := syncer.Status()
	payload := map[string]any{
		"enabled":      true,
		"last_run_at":  rep.LastRunAt.Unix(),
		"changed_dbs":  rep.ChangedDBs,
		"new_messages": rep.NewMessages,
		"errors":       rep.Errors,
		// Chats WeChat renumbered (a reinstall) in the last pass, and source
		// rows skipped because our row at their id is another message.
		"renumbered_chats": rep.RenumberedChats,
		"mismatches":       rep.Mismatches,
	}
	// keys tells the desktop app when to ask for a key refresh; absent until
	// a sync pass has said anything about the keys.
	if ks, known := syncer.Keys(); known {
		payload["keys"] = keysPayload(ks)
	}
	media := wechat.MediaImportReport{}
	voice := wechat.VoiceStatus{}
	if len(importers) > 0 && importers[0] != nil {
		media = importers[0].Status()
		voice = importers[0].VoiceStatus()
	}
	payload["media"] = map[string]any{
		"running": media.Running,
		"scanned": media.Scanned, "imported": media.Imported, "reused": media.Reused,
		"unlinked": media.Unlinked, "failed": media.Failed, "decoded": media.Decoded,
		"decode_failed": media.DecodeFailed, "decode_failure_reasons": media.DecodeFailureReasons,
		// Voice export left the media pass for a schedule of its own; these
		// keys keep the earlier layout and mirror the voice section below.
		"voice_exported": voice.Exported, "voice_reused": voice.Reused,
		"voice_unmatched": voice.Unmatched, "voice_invalid": voice.Invalid,
		"last_run_at": media.LastRunAt.Unix(), "errors": media.Errors,
	}
	// voice is the voice export in flight, or else the latest one: media_dbs
	// is how many media_N.db shards it saw; the counts are summed over the
	// shards it exported, so far; and waiting is how many voice rows, over
	// every shard, still await their voice message. While it runs, phase,
	// shard and rows_done of rows_total say how far it has got.
	// last_completed is the latest run that went through every shard
	// (finished_at 0 before the first).
	done := voice.LastCompleted
	payload["voice"] = map[string]any{
		"running": voice.Running, "media_dbs": voice.MediaDBs,
		"skipped": voice.Skipped, "waiting": voice.Waiting,
		"exported": voice.Exported, "reused": voice.Reused,
		"unmatched": voice.Unmatched, "invalid": voice.Invalid,
		"last_run_at": unixOrZero(voice.LastRunAt), "errors": voice.Errors,
		"phase": voice.Phase, "shard": voice.Shard,
		"rows_done": voice.RowsDone, "rows_total": voice.RowsTotal,
		"last_completed": map[string]any{
			"exported": done.Exported, "reused": done.Reused,
			"unmatched": done.Unmatched, "invalid": done.Invalid,
			"media_dbs": done.MediaDBs, "skipped": done.Skipped, "waiting": done.Waiting,
			"errors":     done.Errors,
			"started_at": unixOrZero(done.StartedAt), "finished_at": unixOrZero(done.FinishedAt),
		},
	}
	if summary, err := store.ImageDecodeSummary(); err == nil {
		payload["image_decode"] = summary
	}
	if stats, err := store.ProbeStats(); err == nil {
		payload["probe"] = stats
	} else {
		payload["probe"] = map[string]any{"error": "unavailable"}
	}
	return payload
}

// keysPayload is the key state as /wechat/status reports it: state is ok,
// missing or bad; since is when it was entered (Unix seconds); dbs_failing is
// how many source databases the latest pass could not decrypt for want of a
// working key.
func keysPayload(ks wechat.KeysStatus) map[string]any {
	return map[string]any{
		"state":       string(ks.State),
		"since":       unixOrZero(ks.Since),
		"dbs_failing": ks.DBsFailing,
	}
}

// unixOrZero is t in Unix seconds, or 0 for the zero time.
func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// withBackupSummary adds, per media kind, how many messages are linked to a
// file; image text recognition progress; and when the chat store was last
// copied to the media volume (0 before the first copy, or when media import
// is off).
func withBackupSummary(payload map[string]any, wc *wechatRuntime) map[string]any {
	if link, err := wc.store.LinkSummary(); err == nil {
		payload["link"] = link
	}
	ocr := map[string]any{"ready": wc.ocrReady}
	if sum, err := wc.store.OCRSummary(); err == nil {
		ocr["done"], ocr["failed"], ocr["total"] = sum.Done, sum.Failed, sum.Total
	}
	payload["ocr"] = ocr
	asr := map[string]any{"ready": wc.asrReady}
	if sum, err := wc.store.TranscriptSummary(); err == nil {
		asr["done"], asr["failed"], asr["total"] = sum.Done, sum.Failed, sum.Total
	}
	payload["asr"] = asr
	var at int64
	if wc.snapshot != nil {
		if t := wc.snapshot.LastAt(); !t.IsZero() {
			at = t.Unix()
		}
	}
	payload["snapshot_at"] = at
	return payload
}

// mcpConfigJSON returns a ready-to-paste Claude Code MCP server entry pointing
// at the loopback endpoint, for WeChat history, the photo library, transcripts,
// the phone's calendar and contacts, the people recognized in photos, and
// the 备忘录 (read and write), carrying a long-lived token.
func mcpConfigJSON(cfg *config.Config) (string, error) {
	tok, err := plugin.Sign(plugin.TokenClaims{
		UserID:      cfg.UserID,
		PluginID:    "wechat.mcp",
		Permissions: api.MCPPermissions,
		ExpiresAt:   time.Now().AddDate(10, 0, 0).Unix(),
	}, pluginSecret(cfg))
	if err != nil {
		return "", err
	}
	doc := map[string]any{
		"mcpServers": map[string]any{
			"rwc": map[string]any{
				"type": "http",
				"url":  fmt.Sprintf("http://127.0.0.1:%d/mcp", wechat.LocalPort),
				"headers": map[string]any{
					"Authorization": "Bearer " + tok,
				},
			},
		},
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// loopbackOnly rejects any request whose source is not a loopback address.
func loopbackOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
