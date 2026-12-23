package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"fmt"
	"github.com/lee7282007/rwc/registry/watch"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/registry/api"
	"github.com/lee7282007/rwc/registry/database"
	"github.com/lee7282007/rwc/registry/sms"
)

//go:embed web/console.html
var consoleHTML []byte

const defaultAppKey = "change-me-app-key"

func main() {
	// Configuration from environment
	dataDir := envOr("DATA_DIR", "/data")
	listenAddr := envOr("LISTEN_ADDR", ":18080")
	appKey := envOr("APP_KEY", defaultAppKey)
	remoteBackupProxyTarget := os.Getenv("REMOTE_BACKUP_PROXY_TARGET")
	jwtSecret := os.Getenv("JWT_SECRET")
	if jwtSecret == "" {
		log.Printf("Warning: JWT_SECRET not set, generating random secret (tokens won't survive restart)")
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			log.Fatalf("Failed to generate JWT secret: %v", err)
		}
		jwtSecret = fmt.Sprintf("%x", b)
	}

	log.Printf("RWC Registry starting...")
	log.Printf("Data dir: %s", dataDir)

	// Initialize database
	db, err := database.Open(dataDir)
	if err != nil {
		log.Fatalf("Failed to open database: %v", err)
	}
	defer db.Close()

	// SMS sender — use Tencent Cloud if credentials are configured
	var smsSender sms.Sender
	tencentSecretID := os.Getenv("TENCENT_SECRET_ID")
	tencentSecretKey := os.Getenv("TENCENT_SECRET_KEY")
	if tencentSecretID != "" && tencentSecretKey != "" {
		appID := envOr("TENCENT_SMS_APP_ID", "")
		signName := envOr("TENCENT_SMS_SIGN_NAME", "")
		templateID := envOr("TENCENT_SMS_TEMPLATE_ID", "")
		ts, err := sms.NewTencentSender(tencentSecretID, tencentSecretKey, appID, signName, templateID)
		if err != nil {
			log.Fatalf("Failed to init Tencent SMS sender: %v", err)
		}
		smsSender = ts
		log.Printf("SMS: using Tencent Cloud (app=%s)", appID)
	} else {
		smsSender = &sms.ConsoleSender{}
		log.Printf("SMS: TENCENT_SECRET_ID/KEY not set, using console sender")
	}

	// Handlers
	wh := api.NewWebHandler(db, smsSender, jwtSecret, consoleHTML)
	h := api.NewHandler(db)
	auth := api.NewAuthHandler(db, smsSender, jwtSecret)
	p2p := api.NewP2PHandler(db)
	mesh := api.NewMeshHandler(db, jwtSecret)
	if v := os.Getenv("MESH_RELAY_BYTES_PER_SEC"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			mesh.RelayBytesPerSec = n
		}
	}

	// HTTP server
	r := newEngine()
	remoteBackupProxy := newRemoteBackupProxy(remoteBackupProxyTarget)

	// CORS
	r.Use(func(c *gin.Context) {
		c.Header("Access-Control-Allow-Origin", "*")
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Content-Type, X-App-Key, Authorization")
		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(204)
			return
		}
		c.Next()
	})

	// App key authentication (skip /health)
	appKeyMiddleware := func(c *gin.Context) {
		if c.Request.URL.Path == "/health" ||
			strings.HasPrefix(c.Request.URL.Path, "/console") ||
			(remoteBackupProxy != nil && isRemoteBackupProxyPath(c.Request.URL.Path)) {
			c.Next()
			return
		}
		key := c.GetHeader("X-App-Key")
		if key != appKey {
			c.AbortWithStatusJSON(401, gin.H{"error": "unauthorized"})
			return
		}
		c.Next()
	}
	r.Use(appKeyMiddleware)

	// ── Health ──
	r.GET("/health", func(c *gin.Context) {
		c.JSON(200, gin.H{"status": "ok"})
	})

	if remoteBackupProxy != nil {
		registerRemoteBackupProxyRoutes(r, remoteBackupProxy)
		log.Printf("Remote backup proxy enabled: %s", remoteBackupProxyTarget)
	}

	// ── Web Console ──
	r.GET("/console", wh.ServeConsole)
	r.GET("/console/login", wh.ServeConsole)

	consoleAPI := r.Group("/console/api")
	{
		consoleAPI.POST("/send-code", wh.SendCode)
		consoleAPI.POST("/login", wh.Login)
		consoleAPI.POST("/logout", wh.Logout)

		authed := consoleAPI.Group("")
		authed.Use(wh.ConsoleAuth())
		{
			authed.GET("/me", wh.Me)
			authed.PUT("/me", wh.UpdateMe)
			authed.GET("/nodes", wh.ListNodes)
			authed.PUT("/nodes/:id", wh.RenameNode)
			authed.DELETE("/nodes/:id", wh.DeleteNode)
			// Node sharing: the owner grants and revokes access.
			authed.GET("/nodes/:id/members", wh.ListNodeMembers)
			authed.POST("/nodes/:id/members", wh.AddNodeMember)
			authed.DELETE("/nodes/:id/members/:userId", wh.RemoveNodeMember)
			authed.DELETE("/nodes/:id/invites/:phone", wh.CancelNodeInvite)
		}
	}

	// ── Public auth routes (X-App-Key only, no JWT) ──
	r.POST("/api/auth/register", auth.Register)
	r.POST("/api/auth/login", auth.Login)
	r.POST("/api/auth/send-code", auth.SendCode)
	r.POST("/api/auth/refresh", auth.RefreshToken)

	// ── Protected routes (X-App-Key + JWT) ──
	protected := r.Group("/api")
	protected.Use(api.JWTAuth(jwtSecret))
	{
		protected.GET("/auth/me", auth.Me)
		protected.GET("/servers", h.GetServers)
		protected.GET("/nodes", h.GetNodes)
		protected.POST("/enroll", h.Enroll)
		protected.POST("/report-ip", h.ReportIP)
		protected.POST("/report-backup-enabled", h.ReportBackupEnabled)
		protected.GET("/discover", h.Discover)
		protected.POST("/verify-token", h.VerifyToken)
		protected.POST("/heartbeat", h.Heartbeat)
		protected.POST("/p2p/offer", p2p.SendOffer)
		protected.GET("/p2p/answer", p2p.PollAnswer)

		// 主机互联: the account's private network of hosts.
		protected.POST("/mesh/register", mesh.Register)
		protected.POST("/mesh/leave", mesh.Leave)
		protected.GET("/mesh/map", mesh.Map)
		protected.GET("/mesh/hosts", mesh.Hosts)
		protected.POST("/mesh/primary", mesh.SetPrimary)
		protected.GET("/mesh/relay", mesh.Relay)
		protected.GET("/mesh/join/lookup", mesh.JoinLookup)
		protected.POST("/mesh/join/approve", mesh.JoinApprove)
	}

	// A server with no desktop asks to join and waits for the phone's
	// approval; it has no login yet, so these are X-App-Key only.
	r.POST("/api/mesh/join", mesh.JoinStart)
	r.GET("/api/mesh/join/poll", mesh.JoinPoll)

	// ── P2P signaling, node side (X-App-Key trust, same as /api/v0) ──
	r.GET("/api/p2p/node/poll", p2p.NodePoll)
	r.POST("/api/p2p/node/answer", p2p.NodeAnswer)

	// ── Legacy routes (X-App-Key only, no JWT, shared "rwc" user) ──
	legacy := r.Group("/api/v0")
	{
		legacy.POST("/enroll", h.EnrollLegacy)
		legacy.POST("/report-ip", h.ReportIP)
		legacy.POST("/report-backup-enabled", h.ReportBackupEnabled)
		legacy.GET("/discover", h.Discover)
		legacy.POST("/verify-token", h.VerifyToken)
		legacy.POST("/heartbeat", h.Heartbeat)
	}

	// Background cleanup for expired tokens and SMS codes
	go func() {
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			db.CleanExpiredRefreshTokens()
			db.CleanExpiredSMSCodes()
		}
	}()

	startNodeWatch(db, smsSender)

	if closer, err := startSTUNServer(envOr("STUN_LISTEN_ADDR", ":3478")); err != nil {
		log.Printf("STUN disabled: %v", err)
	} else if closer != nil {
		defer closer.Close()
	}

	log.Printf("Listening on %s", listenAddr)
	if err := r.Run(listenAddr); err != nil {
		log.Fatalf("Server failed: %v", err)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func newRemoteBackupProxy(rawTarget string) *httputil.ReverseProxy {
	if rawTarget == "" {
		return nil
	}
	target, err := url.Parse(rawTarget)
	if err != nil {
		log.Printf("REMOTE_BACKUP_PROXY_TARGET ignored: %v", err)
		return nil
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	originalDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		originalDirector(req)
		req.Host = target.Host
		req.Header.Set("X-Forwarded-Host", req.Host)
		req.Header.Set("X-Forwarded-Proto", req.URL.Scheme)
	}
	return proxy
}

// relayedPrefixes are the storage node's API, forwarded through the reverse
// tunnel so phones reach their node away from home. A node feature whose
// path is missing here works on home Wi-Fi and nowhere else.
var relayedPrefixes = []string{
	"/api/agents",
	"/api/albums",
	"/api/apps",
	"/api/calendar",
	"/api/contacts",
	"/api/devices",
	"/api/dispatch",
	"/api/documents",
	"/api/materials",
	"/api/memo-workers",
	"/api/memos",
	"/api/network",
	"/api/photos",
	"/api/recordings",
	"/api/system",
	"/api/tabs",
	"/api/wiki",
	"/api/x", // built-in plugins: /api/x and /api/x/<id>/...
}

func registerRemoteBackupProxyRoutes(r *gin.Engine, proxy *httputil.ReverseProxy) {
	handler := func(c *gin.Context) {
		proxy.ServeHTTP(c.Writer, c.Request)
	}
	r.Any("/qr.png", handler)
	r.Any("/api/config", handler)
	for _, prefix := range relayedPrefixes {
		r.Any(prefix, handler)
		r.Any(prefix+"/*path", handler)
	}
}

func isRemoteBackupProxyPath(path string) bool {
	if path == "/qr.png" || path == "/api/config" {
		return true
	}
	for _, prefix := range relayedPrefixes {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

// startNodeWatch tells a node's owner when it stops sending heartbeats.
//
//	NODE_OFFLINE_ALERT_AFTER       how long without a heartbeat counts as down (default 10m)
//	ALERT_WEBHOOK_URL              企业微信 / 钉钉 group robot webhook
//	TENCENT_SMS_ALERT_TEMPLATE_ID  approved template taking {node name, minutes}
//
// With neither channel set, outages are only logged.
func startNodeWatch(db *database.DB, smsSender sms.Sender) {
	after := 10 * time.Minute
	if v := os.Getenv("NODE_OFFLINE_ALERT_AFTER"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d >= time.Minute {
			after = d
		} else {
			log.Printf("Node watch: ignoring NODE_OFFLINE_ALERT_AFTER=%q", v)
		}
	}

	notifiers := watch.Multi{watch.LogNotifier{}}
	channels := []string{}
	if url := os.Getenv("ALERT_WEBHOOK_URL"); url != "" {
		notifiers = append(notifiers, &watch.WebhookNotifier{URL: url})
		channels = append(channels, "webhook")
	}
	if tpl := os.Getenv("TENCENT_SMS_ALERT_TEMPLATE_ID"); tpl != "" {
		if ts, ok := smsSender.(watch.TemplateSender); ok {
			notifiers = append(notifiers, &watch.SMSNotifier{Sender: ts, TemplateID: tpl})
			channels = append(channels, "sms")
		} else {
			log.Printf("Node watch: TENCENT_SMS_ALERT_TEMPLATE_ID set but SMS is not configured")
		}
	}
	if len(channels) == 0 {
		channels = append(channels, "log only")
	}
	log.Printf("Node watch: offline after %s, alerts via %s", after, strings.Join(channels, ", "))

	w := &watch.Watcher{DB: db, OfflineAfter: after, Notifier: notifiers, Now: time.Now}
	go w.Run(context.Background(), time.Minute)
}

// newEngine trusts X-Forwarded-For only from a proxy on this machine or its
// private network (nginx, Docker). gin trusts everyone by default, which lets
// a caller pick the address the login-code limits count by.
func newEngine() *gin.Engine {
	r := gin.Default()
	if err := r.SetTrustedProxies([]string{
		"127.0.0.0/8", "::1/128", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7",
	}); err != nil {
		log.Fatalf("trusted proxies: %v", err)
	}
	return r
}
