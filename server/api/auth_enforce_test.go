package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/database"
)

// enforcingRouter serves the routes enforcement has to get right: a probe that
// stands in for a normal API call, and the real reachability endpoint.
func enforcingRouter(v *auth.Verifier, db *database.DB, enabled bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(ShadowAuth(v, NewAuthStats(), db))
	r.Use(RequireAuth(enabled))
	r.GET("/api/photos", func(c *gin.Context) { c.String(http.StatusOK, "photos") })
	r.GET("/api/system/status", func(c *gin.Context) { c.String(http.StatusOK, "up") })
	r.POST("/api/devices/register", func(c *gin.Context) { c.String(http.StatusOK, "registered") })
	return r
}

func call(r *gin.Engine, method, path string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestEnforcementOffLetsEverythingThrough(t *testing.T) {
	r := enforcingRouter(nil, nil, false)

	if got := call(r, http.MethodGet, "/api/photos", nil).Code; got != http.StatusOK {
		t.Errorf("unauthenticated request with enforcement off = %d, want 200", got)
	}
}

func TestEnforcementRefusesAnUnauthenticatedRequest(t *testing.T) {
	r := enforcingRouter(nil, nil, true)

	if got := call(r, http.MethodGet, "/api/photos", nil).Code; got != http.StatusUnauthorized {
		t.Errorf("unauthenticated request = %d, want 401", got)
	}
}

func TestEnforcementAdmitsEachKindOfCredential(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()
	deviceToken, err := db.IssueDeviceCredential("dev-1", "user-1")
	if err != nil {
		t.Fatalf("IssueDeviceCredential() error = %v", err)
	}

	v := auth.New(stubLookup{userID: "user-1"}, time.Minute, time.Hour)
	r := enforcingRouter(v, db, true)

	for name, headers := range map[string]map[string]string{
		"account token":     {"Authorization": "Bearer good"},
		"device credential": {"X-Device-Token": deviceToken},
	} {
		if got := call(r, http.MethodGet, "/api/photos", headers).Code; got != http.StatusOK {
			t.Errorf("%s = %d, want 200", name, got)
		}
	}
}

// The desktop app spawns the node and identifies itself with a spawn-time
// secret. It has no account, so enforcement must not lock it out of the node
// it is running.
func TestEnforcementAdmitsTheBundledDesktopApp(t *testing.T) {
	t.Setenv("RWC_LOCAL_TOKEN", "spawn-secret")
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(ShadowAuth(nil, NewAuthStats(), nil))
	r.Use(RequireAuth(true))
	r.GET("/api/photos", func(c *gin.Context) { c.String(http.StatusOK, "photos") })

	got := call(r, http.MethodGet, "/api/photos",
		map[string]string{"X-Local-Token": "spawn-secret"}).Code
	if got != http.StatusOK {
		t.Errorf("desktop app = %d, want 200", got)
	}
}

// The desktop app polls this endpoint to find out whether the server it just
// spawned has finished starting, and the phone probes it to decide whether the
// LAN route is usable. Both run before any credential is in hand.
func TestEnforcementLeavesTheReachabilityProbeOpen(t *testing.T) {
	r := enforcingRouter(nil, nil, true)

	if got := call(r, http.MethodGet, "/api/system/status", nil).Code; got != http.StatusOK {
		t.Errorf("status probe = %d, want 200", got)
	}
}

// A phone whose device credential was revoked still holds it in storage and
// sends it on every request. If that refused the registration call it could
// never obtain a working one — the app would be bricked against this node.
func TestEnforcementLetsAStaleDeviceReRegister(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()
	stale, _ := db.IssueDeviceCredential("dev-1", "user-1")
	if err := db.RevokeDeviceCredentials("dev-1"); err != nil {
		t.Fatalf("RevokeDeviceCredentials() error = %v", err)
	}

	v := auth.New(stubLookup{userID: "user-1"}, time.Minute, time.Hour)
	r := enforcingRouter(v, db, true)

	got := call(r, http.MethodPost, "/api/devices/register", map[string]string{
		"X-Device-Token": stale,
		"Authorization":  "Bearer good",
	}).Code
	if got != http.StatusOK {
		t.Errorf("re-registration with a stale device credential = %d, want 200", got)
	}
}

// A stale device credential on its own is still worth nothing.
func TestEnforcementRefusesAStaleDeviceCredentialAlone(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()
	stale, _ := db.IssueDeviceCredential("dev-1", "user-1")
	if err := db.RevokeDeviceCredentials("dev-1"); err != nil {
		t.Fatalf("RevokeDeviceCredentials() error = %v", err)
	}

	r := enforcingRouter(nil, db, true)

	got := call(r, http.MethodGet, "/api/photos",
		map[string]string{"X-Device-Token": stale}).Code
	if got != http.StatusUnauthorized {
		t.Errorf("revoked credential alone = %d, want 401", got)
	}
}

// Offline grace exists so a node with no route to the registry keeps serving a
// phone it has already verified. Enforcement must honour it, or losing the
// registry would take backups down with it.
func TestEnforcementHonoursOfflineGrace(t *testing.T) {
	lookup := &flakyLookup{userID: "user-1"}
	v := auth.New(lookup, time.Millisecond, time.Hour)
	r := enforcingRouter(v, nil, true)

	headers := map[string]string{"Authorization": "Bearer good"}
	if got := call(r, http.MethodGet, "/api/photos", headers).Code; got != http.StatusOK {
		t.Fatalf("first call = %d, want 200", got)
	}

	lookup.down = true
	time.Sleep(2 * time.Millisecond) // let the verification cache go stale

	if got := call(r, http.MethodGet, "/api/photos", headers).Code; got != http.StatusOK {
		t.Errorf("call while the registry is down = %d, want 200", got)
	}
}

type flakyLookup struct {
	userID string
	down   bool
}

func (f *flakyLookup) LookupUser(string) (string, error) {
	if f.down {
		return "", errors.New("registry unreachable")
	}
	return f.userID, nil
}
