package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/storage"
)

// relayedFrom is what the registry's reverse proxy adds to every request it
// forwards through the tunnel: the phone's address in X-Forwarded-For.
const relayedFrom = "203.0.113.7"

// relayNode is the node exactly as main.go builds it, with enforcement off:
// the state every node in the field is in today.
func relayNode(t *testing.T) (*gin.Engine, *database.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("RWC_ENFORCE_AUTH", "")
	t.Setenv("RWC_LOCAL_TOKEN", "spawn-secret")
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	v := auth.New(stubLookup{userID: "owner-1"}, time.Minute, time.Hour)
	return SetupRouter(db, store, nil, nil, nil, personalCfg(true), v, nil), db
}

func relayed(headers map[string]string) map[string]string {
	out := map[string]string{"X-Forwarded-For": relayedFrom}
	for k, v := range headers {
		out[k] = v
	}
	return out
}

// Anyone who knows the relay's public address reaches the node through it.
// Without a credential they must get nothing: not the library, not the device
// list, not the settings, and certainly not the delete button.
func TestRelayRefusesAnonymousRequests(t *testing.T) {
	r, _ := relayNode(t)

	for _, rt := range []struct{ method, path string }{
		{http.MethodGet, "/api/photos"},
		{http.MethodGet, "/api/photos/p-1"},
		{http.MethodGet, "/api/photos/p-1/original"},
		{http.MethodGet, "/api/photos/p-1/thumb/small"},
		{http.MethodGet, "/api/photos/p-1/play"},
		{http.MethodDelete, "/api/photos/p-1"},
		{http.MethodGet, "/api/devices"},
		{http.MethodDelete, "/api/devices/d-1"},
		{http.MethodGet, "/api/config"},
		{http.MethodPut, "/api/config"},
		{http.MethodGet, "/api/albums"},
		{http.MethodGet, "/api/recordings"},
		{http.MethodGet, "/api/network/logs"},
		{http.MethodPost, "/api/system/cleanup"},
		{http.MethodGet, "/api/system/auth-status"},
		{http.MethodGet, "/api/photos/resumable/u-1"},
	} {
		if got := call(r, rt.method, rt.path, relayed(nil)).Code; got != http.StatusUnauthorized {
			t.Errorf("relayed anonymous %s %s = %d, want 401", rt.method, rt.path, got)
		}
	}
}

// A relayed credential the node refuses is no better than none.
func TestRelayRefusesARevokedDeviceCredential(t *testing.T) {
	r, db := relayNode(t)
	stale, _ := db.IssueDeviceCredential("dev-1", "owner-1")
	if err := db.RevokeDeviceCredentials("dev-1"); err != nil {
		t.Fatal(err)
	}

	got := call(r, http.MethodGet, "/api/devices",
		relayed(map[string]string{"X-Device-Token": stale})).Code
	if got != http.StatusUnauthorized {
		t.Errorf("relayed revoked credential = %d, want 401", got)
	}
}

// The phone away from home: every credential it can hold must still work.
func TestRelayAdmitsThePhonesCredentials(t *testing.T) {
	r, db := relayNode(t)
	deviceToken, err := db.IssueDeviceCredential("dev-1", "owner-1")
	if err != nil {
		t.Fatal(err)
	}

	for name, headers := range map[string]map[string]string{
		"account token":     {"Authorization": "Bearer good"},
		"device credential": {"X-Device-Token": deviceToken},
	} {
		if got := call(r, http.MethodGet, "/api/devices", relayed(headers)).Code; got != http.StatusOK {
			t.Errorf("relayed %s = %d, want 200", name, got)
		}
	}
}

// The phone probes the relay before it has decided which route to use.
func TestRelayLeavesTheReachabilityProbeOpen(t *testing.T) {
	r := enforcingRouter(nil, nil, false)

	if got := call(r, http.MethodGet, "/api/system/status", relayed(nil)).Code; got != http.StatusOK {
		t.Errorf("relayed status probe = %d, want 200", got)
	}
}

// Background uploads always go over the relay, and the ones already queued on
// a phone may carry no credential (iOS sends its device credential only when
// it has one; the Android foreground task sends none at all; the Dio that opens
// large-file sessions for the iOS handoff sends none either). Refusing them
// would silently stop backups, so the upload routes keep working until the
// counters show every one arriving with a credential.
func TestRelayKeepsBackgroundUploadsWorking(t *testing.T) {
	r, _ := relayNode(t)

	for _, rt := range []struct{ method, path string }{
		{http.MethodPost, "/api/photos/upload"},
		{http.MethodPost, "/api/photos/resumable/init"},
		{http.MethodPut, "/api/photos/resumable/u-1"},
		{http.MethodPost, "/api/photos/resumable/u-1/complete"},
		{http.MethodPost, "/api/photos/check-duplicates"},
	} {
		if got := call(r, rt.method, rt.path, relayed(nil)).Code; got == http.StatusUnauthorized {
			t.Errorf("relayed background upload %s %s was refused", rt.method, rt.path)
		}
	}
}

// LAN-direct, P2P and the desktop app reach the node without the relay, and
// none of them changes until full enforcement is switched on.
func TestDirectRequestsAreUnchanged(t *testing.T) {
	r, _ := relayNode(t)

	if got := call(r, http.MethodGet, "/api/devices", nil).Code; got != http.StatusOK {
		t.Errorf("direct anonymous request = %d, want 200 while enforcement is off", got)
	}
	got := call(r, http.MethodGet, "/api/devices",
		map[string]string{"X-Local-Token": "spawn-secret"}).Code
	if got != http.StatusOK {
		t.Errorf("desktop app = %d, want 200", got)
	}
}

// Full enforcement covers everything; the upload grace only softens the
// relay-only stage before it.
func TestFullEnforcementRefusesAnonymousRelayedUploads(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(ShadowAuth(nil, NewAuthStats(), nil))
	r.Use(RequireAuth(true))
	r.POST("/api/photos/upload", func(c *gin.Context) { c.String(http.StatusOK, "stored") })

	if got := call(r, http.MethodPost, "/api/photos/upload", relayed(nil)).Code; got != http.StatusUnauthorized {
		t.Errorf("relayed anonymous upload under full enforcement = %d, want 401", got)
	}
}

// The counters must say which relayed routes still arrive without a
// credential, separately from LAN and P2P: that is what decides when the
// upload grace can go.
func TestAuthStatusReportsRelayedRoutesSeparately(t *testing.T) {
	r, _ := relayNode(t)

	call(r, http.MethodPost, "/api/photos/upload", relayed(nil))
	call(r, http.MethodPost, "/api/photos/upload", relayed(nil))
	call(r, http.MethodGet, "/api/albums", nil)

	w := call(r, http.MethodGet, "/api/system/auth-status",
		map[string]string{"X-Local-Token": "spawn-secret"})
	if w.Code != http.StatusOK {
		t.Fatalf("auth-status = %d", w.Code)
	}
	var body struct {
		Relay map[string]int `json:"relay_unauthed_paths"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if got := body.Relay["POST /api/photos/upload"]; got != 2 {
		t.Errorf("relayed uncredentialed uploads = %d, want 2 (%v)", got, body.Relay)
	}
	if _, ok := body.Relay["GET /api/albums"]; ok {
		t.Errorf("a direct request was counted as relayed: %v", body.Relay)
	}
}

// The upload grace names routes by their template. If one is renamed and the
// grace isn't, background uploads over the relay start failing — so every
// graced route must exist on the real router.
func TestRelayUploadGraceNamesRealRoutes(t *testing.T) {
	r, _ := relayNode(t)
	registered := map[string]bool{}
	for _, ri := range r.Routes() {
		registered[ri.Method+" "+ri.Path] = true
	}
	for route := range relayUploadGrace {
		if !registered[route] {
			t.Errorf("relay upload grace names %q, which the router does not serve", route)
		}
	}
}
