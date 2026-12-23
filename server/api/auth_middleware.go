package api

import (
	"crypto/subtle"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/database"
)

const (
	authUserIDKey = "auth_user_id"
	authStatusKey = "auth_status"
)

// Auth outcomes, recorded on every request so coverage can be observed before
// anything is enforced.
const (
	AuthMissing  = "missing"  // no Authorization header
	AuthValid    = "valid"    // verified against the registry (or fresh cache)
	AuthGrace    = "grace"    // registry unreachable, honoured a prior verification
	AuthRejected = "rejected" // registry said no, or verification impossible
	AuthLocal    = "local"    // the bundled desktop app, via its spawn-time secret
	AuthDevice   = "device"   // a device credential this node issued
)

// AuthStats counts outcomes so the shadow phase can answer "is every client
// actually sending a token yet?" without trawling logs.
type AuthStats struct {
	mu         sync.Mutex
	counts     map[string]int
	paths      map[string]int // request paths seen without a token
	relayPaths map[string]int // the same, for requests that came over the relay, by "METHOD path"
}

func NewAuthStats() *AuthStats {
	return &AuthStats{counts: map[string]int{}, paths: map[string]int{}, relayPaths: map[string]int{}}
}

func (s *AuthStats) record(status, method, path string, relayed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.counts[status]++
	if status == AuthMissing || status == AuthRejected {
		// Bounded: a node serves a fixed set of routes.
		if len(s.paths) < 200 {
			s.paths[path]++
		}
		if relayed && len(s.relayPaths) < 200 {
			s.relayPaths[method+" "+path]++
		}
	}
}

// Snapshot returns the counts so far.
func (s *AuthStats) Snapshot() (counts map[string]int, unauthedPaths map[string]int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	counts = make(map[string]int, len(s.counts))
	for k, v := range s.counts {
		counts[k] = v
	}
	unauthedPaths = make(map[string]int, len(s.paths))
	for k, v := range s.paths {
		unauthedPaths[k] = v
	}
	return counts, unauthedPaths
}

// RelayUnauthed returns the relayed routes seen without a usable credential,
// keyed "METHOD path". It is what decides when relayUploadGrace can go.
func (s *AuthStats) RelayUnauthed() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]int, len(s.relayPaths))
	for k, v := range s.relayPaths {
		out[k] = v
	}
	return out
}

// ShadowAuth records who each request belongs to without ever blocking it.
//
// This is the observation phase of adding auth: clients are updated to send a
// token, and the counters show when every one of them actually does. Only then
// is enforcement switched on — flipping it before the phone app is updated
// would lock the user out of their own backups.
func ShadowAuth(v *auth.Verifier, stats *AuthStats, db *database.DB) gin.HandlerFunc {
	localToken := os.Getenv("RWC_LOCAL_TOKEN")
	return func(c *gin.Context) {
		status, userID := classify(c, v, localToken, db)
		c.Set(authStatusKey, status)
		if userID != "" {
			c.Set(authUserIDKey, userID)
		}
		stats.record(status, c.Request.Method, c.FullPath(), viaRelay(c.Request))
		c.Next()
	}
}

// EnforcementEnabled reports whether this node refuses uncredentialed
// requests. Off by default: turning it on before every client path is known to
// carry a credential would lock the user out of their own backups, so it is an
// explicit choice made once the shadow counters show full coverage.
func EnforcementEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("RWC_ENFORCE_AUTH"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// enforcementExempt lists routes that must answer without a credential.
//
// The reachability probe is the only one. The desktop app polls it to learn
// whether the server it just spawned has finished starting, and the phone
// probes it to decide whether the LAN route works — both before any credential
// is in hand. It reports liveness, counts and free space, nothing about the
// photos themselves.
var enforcementExempt = map[string]bool{
	"/api/system/status": true,
}

// relayUploadGrace lists the routes a relayed request may still use without
// a credential while full enforcement is off, by "METHOD route".
//
// They are the background upload routes. iOS background uploads always go
// over the relay and carry the device credential only when the phone holds
// one; the Dio that opens their large-file sessions (BackupService's handoff)
// and the Android foreground task send none at all. Refusing them would stop
// backups without anyone noticing. What they let an anonymous caller do is
// add files and ask whether given hashes are already stored — never list,
// read, change or delete anything. relay_unauthed_paths in
// /api/system/auth-status shows when they arrive credentialed and this can go.
var relayUploadGrace = map[string]bool{
	"POST /api/photos/upload":                 true,
	"POST /api/photos/resumable/init":         true,
	"PUT /api/photos/resumable/:id":           true,
	"POST /api/photos/resumable/:id/complete": true,
	"POST /api/photos/check-duplicates":       true,
}

// viaRelay reports whether a request came through the registry's relay.
//
// The registry forwards with Go's reverse proxy, which always sets
// X-Forwarded-For to the caller's address; a caller cannot make it leave the
// header out. Nothing that reaches the node directly sets it — not the LAN
// route, not the P2P bridge (raw TCP to loopback), not the desktop app — so a
// direct client that adds one only holds itself to the stricter rule.
//
// The source address can't serve: the reverse tunnel delivers relayed
// requests from 127.0.0.1, exactly like the P2P bridge and the desktop app.
func viaRelay(r *http.Request) bool {
	return len(r.Header.Values("X-Forwarded-For")) > 0
}

// RequireAuth refuses requests that carry no usable credential.
//
// Relayed requests are held to it always, since anyone who knows the relay's
// public address reaches the node through it; only the reachability probe
// and relayUploadGrace are let through. enforceAll extends it to every route
// and every way in, grace included.
//
// It runs after ShadowAuth, which has already worked out what the request
// brought; this only acts on that verdict, so both agree by construction.
func RequireAuth(enforceAll bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if enforcementExempt[c.Request.URL.Path] {
			c.Next()
			return
		}
		if !enforceAll && (!viaRelay(c.Request) ||
			relayUploadGrace[c.Request.Method+" "+c.FullPath()]) {
			c.Next()
			return
		}
		switch status, _ := c.Get(authStatusKey); status {
		case AuthMissing, AuthRejected:
			c.AbortWithStatusJSON(http.StatusUnauthorized,
				gin.H{"error": "authentication required"})
		default:
			c.Next()
		}
	}
}

func classify(c *gin.Context, v *auth.Verifier, localToken string, db *database.DB) (status, userID string) {
	// The bundled desktop app has no registry token and must keep working
	// offline, so it is trusted via a secret its parent process hands the node
	// at spawn time.
	//
	// The source address deliberately plays no part in this. On a node with a
	// reverse tunnel every relayed request arrives from 127.0.0.1, and the P2P
	// bridge dials 127.0.0.1 too, so "came from loopback" identifies phone
	// traffic just as readily as the local app.
	if localToken != "" && subtle.ConstantTimeCompare(
		[]byte(c.GetHeader("X-Local-Token")), []byte(localToken)) == 1 {
		return AuthLocal, ""
	}

	// A device credential is checked first: it is a local database lookup, so
	// it costs no registry round trip and keeps working while the registry is
	// unreachable — which is exactly what background uploads need.
	staleDevice := false
	if dt := strings.TrimSpace(c.GetHeader("X-Device-Token")); dt != "" && db != nil {
		if cred, err := db.LookupDeviceCredential(dt); err == nil && cred != nil {
			go db.TouchDeviceCredential(dt)
			return AuthDevice, cred.UserID
		}
		// Unknown: revoked, forged, or issued by a database this node has since
		// been restored from a backup of. It grants nothing by itself — but the
		// phone sends this header on every request, so refusing outright would
		// also refuse the /devices/register call that mints a replacement, and
		// the app could never recover. Fall through to the account token, which
		// is a real credential and no weaker for the stale header being present.
		staleDevice = true
	}

	header := c.GetHeader("Authorization")
	if !strings.HasPrefix(header, "Bearer ") {
		return rejectedOrMissing(staleDevice)
	}
	token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	if token == "" {
		return rejectedOrMissing(staleDevice)
	}
	if v == nil {
		return rejectedOrMissing(staleDevice)
	}

	res, err := v.Verify(token)
	if err != nil {
		return AuthRejected, ""
	}
	if res.FromGrace {
		return AuthGrace, res.UserID
	}
	return AuthValid, res.UserID
}

// rejectedOrMissing distinguishes "brought nothing" from "brought a credential
// we refused", so the counters stay honest about which it was.
func rejectedOrMissing(staleDevice bool) (string, string) {
	if staleDevice {
		return AuthRejected, ""
	}
	return AuthMissing, ""
}

// AuthStatus reports shadow-mode coverage: how many requests carried a valid
// token, and which routes are still arriving without one.
func (h *SystemHandler) AuthStatus(c *gin.Context) {
	if h.authStats == nil {
		c.JSON(http.StatusOK, gin.H{"enforcing": false, "counts": gin.H{}})
		return
	}
	counts, paths := h.authStats.Snapshot()
	c.JSON(http.StatusOK, gin.H{
		"enforcing":            EnforcementEnabled(),
		"counts":               counts,
		"unauthed_paths":       paths,
		"relay_unauthed_paths": h.authStats.RelayUnauthed(),
	})
}

// authUserID returns the account a request was verified as, or "".
func authUserID(c *gin.Context) string {
	v, _ := c.Get(authUserIDKey)
	s, _ := v.(string)
	return s
}

// photoScope returns the account whose photos this request may see, or "" for
// the whole library.
//
// Unrestricted for the node's owner and for the bundled desktop app: the
// product decision is that the admin may see users' photos, and the owner has the files on their own
// disk anyway. A member sees only what they uploaded.
//
// Also unrestricted when nothing was verified, which keeps behaviour identical
// while enforcement is off. Once it is on, such a request is refused before it
// reaches a handler.
func photoScope(c *gin.Context, nodeOwner string) string {
	if status, _ := c.Get(authStatusKey); status == AuthLocal {
		return ""
	}
	userID := authUserID(c)
	if userID == "" || userID == nodeOwner {
		return ""
	}
	return userID
}

// ownScope is the one account whose things this request acts on: the
// verified account, else the node's owner (the desktop app beside the node,
// and any request that verified nothing — the account an upload would land
// under). Never "" on a bound node.
//
// Recordings and memos use it alone, so the node's owner does not see the
// other users': unlike photos there is no space to tidy up in someone's
// recordings or to-do list, only their private life. Lists of photos and
// albums start from it too (listScope).
func ownScope(c *gin.Context, nodeOwner string) string {
	if uid := authUserID(c); uid != "" {
		return uid
	}
	return nodeOwner
}

// listScope is the account whose photos and albums a list shows, "" for the
// whole node.
//
// Everyone, the node's owner included, gets their own by default, so the
// other users' photos are not mixed into the owner's timeline. The owner (or the
// desktop app on this machine) asks for the whole node with ?view=all: the
// 管理视图 for tidying up space. Anyone else asking for it gets their own.
//
// Reads of a single photo, an album or a thumbnail keep photoScope, so a
// photo the 管理视图 lists can still be opened.
func listScope(c *gin.Context, nodeOwner string) string {
	if c.Query("view") == "all" && mayViewAll(c, nodeOwner) {
		return ""
	}
	return ownScope(c, nodeOwner)
}

// mayViewAll reports whether this request may see the whole node: the
// desktop app beside it, or the node's owner verified as such.
func mayViewAll(c *gin.Context, nodeOwner string) bool {
	if status, _ := c.Get(authStatusKey); status == AuthLocal {
		return true
	}
	uid := authUserID(c)
	return uid != "" && uid == nodeOwner
}
