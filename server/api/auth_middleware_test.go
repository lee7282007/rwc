package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/registry"
)

type stubLookup struct {
	userID string
	err    error
}

func (s stubLookup) LookupUser(string) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	return s.userID, nil
}

// shadowRouter serves /probe behind the shadow middleware, reporting what the
// middleware concluded.
func shadowRouter(l auth.Lookup) (*gin.Engine, *AuthStats) {
	gin.SetMode(gin.TestMode)
	stats := NewAuthStats()
	var v *auth.Verifier
	if l != nil {
		v = auth.New(l, time.Minute, time.Hour)
	}
	r := gin.New()
	r.Use(ShadowAuth(v, stats, nil))
	r.GET("/probe", func(c *gin.Context) {
		status, _ := c.Get(authStatusKey)
		c.JSON(http.StatusOK, gin.H{
			"status": status,
			"user":   authUserID(c),
		})
	})
	return r, stats
}

func probe(t *testing.T, r *gin.Engine, token, remoteAddr string) (int, string, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/probe", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if remoteAddr != "" {
		req.RemoteAddr = remoteAddr
	}
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, req)
	var body struct {
		Status string `json:"status"`
		User   string `json:"user"`
	}
	json.Unmarshal(resp.Body.Bytes(), &body)
	return resp.Code, body.Status, body.User
}

// The defining property of the shadow phase: nothing is ever blocked. If this
// regresses, switching the middleware on locks users out of their own backups.
func TestShadowAuthNeverBlocks(t *testing.T) {
	cases := []struct {
		name  string
		l     auth.Lookup
		token string
	}{
		{"no token", stubLookup{userID: "u1"}, ""},
		{"good token", stubLookup{userID: "u1"}, "tok"},
		{"rejected token", stubLookup{err: registry.ErrUnauthorized}, "tok"},
		{"registry down", stubLookup{err: errors.New("unreachable")}, "tok"},
		{"no verifier", nil, "tok"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := shadowRouter(tc.l)
			code, _, _ := probe(t, r, tc.token, "203.0.113.5:1234")
			if code != http.StatusOK {
				t.Errorf("status = %d, want 200 — shadow mode must not block", code)
			}
		})
	}
}

func TestShadowAuthClassifiesOutcomes(t *testing.T) {
	remote := "203.0.113.5:1234"

	r, _ := shadowRouter(stubLookup{userID: "u1"})
	if _, status, user := probe(t, r, "tok", remote); status != AuthValid || user != "u1" {
		t.Errorf("valid token → status=%q user=%q, want %q/u1", status, user, AuthValid)
	}

	r, _ = shadowRouter(stubLookup{userID: "u1"})
	if _, status, _ := probe(t, r, "", remote); status != AuthMissing {
		t.Errorf("no token → %q, want %q", status, AuthMissing)
	}

	r, _ = shadowRouter(stubLookup{err: registry.ErrUnauthorized})
	if _, status, user := probe(t, r, "tok", remote); status != AuthRejected || user != "" {
		t.Errorf("rejected → status=%q user=%q, want %q/empty", status, user, AuthRejected)
	}
}

// The bundled desktop app is trusted by a secret handed to the node at spawn,
// never by its source address.
func TestShadowAuthTrustsTheLocalSecret(t *testing.T) {
	t.Setenv("RWC_LOCAL_TOKEN", "s3cret")
	r, _ := shadowRouter(stubLookup{userID: "u1"})

	req := httptest.NewRequest(http.MethodGet, "/probe", nil)
	req.Header.Set("X-Local-Token", "s3cret")
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, req)
	var body struct {
		Status string `json:"status"`
	}
	json.Unmarshal(resp.Body.Bytes(), &body)
	if body.Status != AuthLocal {
		t.Errorf("local secret → %q, want %q", body.Status, AuthLocal)
	}
}

// The reverse tunnel makes every relayed phone request arrive from 127.0.0.1,
// and the P2P bridge dials loopback too. Trusting the source address would
// hand those requests the local app's privileges.
func TestShadowAuthDoesNotTrustLoopbackAddress(t *testing.T) {
	t.Setenv("RWC_LOCAL_TOKEN", "s3cret")
	r, _ := shadowRouter(stubLookup{userID: "u1"})

	if _, status, _ := probe(t, r, "", "127.0.0.1:5555"); status != AuthMissing {
		t.Errorf("loopback without the secret → %q, want %q", status, AuthMissing)
	}
}

// A wrong secret must not be mistaken for the local app.
func TestShadowAuthRejectsWrongLocalSecret(t *testing.T) {
	t.Setenv("RWC_LOCAL_TOKEN", "s3cret")
	r, _ := shadowRouter(stubLookup{userID: "u1"})

	req := httptest.NewRequest(http.MethodGet, "/probe", nil)
	req.Header.Set("X-Local-Token", "guess")
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, req)
	var body struct {
		Status string `json:"status"`
	}
	json.Unmarshal(resp.Body.Bytes(), &body)
	if body.Status == AuthLocal {
		t.Error("a wrong secret was accepted as the local app")
	}
}

// An outage must show up as its own state, not silently as "valid", so the
// operator can tell degraded auth from healthy auth.
func TestShadowAuthReportsGraceSeparately(t *testing.T) {
	stats := NewAuthStats()
	l := &togglingLookup{userID: "u1"}
	v := auth.New(l, time.Nanosecond, time.Hour)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(ShadowAuth(v, stats, nil))
	r.GET("/probe", func(c *gin.Context) {
		status, _ := c.Get(authStatusKey)
		c.JSON(http.StatusOK, gin.H{"status": status, "user": authUserID(c)})
	})

	if _, status, _ := probe(t, r, "tok", "203.0.113.5:1"); status != AuthValid {
		t.Fatalf("first call → %q, want valid", status)
	}
	l.down = true
	_, status, user := probe(t, r, "tok", "203.0.113.5:1")
	if status != AuthGrace {
		t.Errorf("during outage → %q, want %q", status, AuthGrace)
	}
	if user != "u1" {
		t.Errorf("user = %q, want u1 — grace must still identify the account", user)
	}
}

type togglingLookup struct {
	userID string
	down   bool
}

func (t *togglingLookup) LookupUser(string) (string, error) {
	if t.down {
		return "", errors.New("registry unreachable")
	}
	return t.userID, nil
}

// Coverage counters are the whole point of the shadow phase.
func TestAuthStatsCountsOutcomesAndPaths(t *testing.T) {
	r, stats := shadowRouter(stubLookup{userID: "u1"})
	probe(t, r, "tok", "203.0.113.5:1")
	probe(t, r, "", "203.0.113.5:1")
	probe(t, r, "", "203.0.113.5:1")

	counts, paths := stats.Snapshot()
	if counts[AuthValid] != 1 {
		t.Errorf("valid = %d, want 1", counts[AuthValid])
	}
	if counts[AuthMissing] != 2 {
		t.Errorf("missing = %d, want 2", counts[AuthMissing])
	}
	if paths["/probe"] != 2 {
		t.Errorf("unauthed path count = %d, want 2", paths["/probe"])
	}
}

// A device credential must be honoured without any registry involvement — that
// is the whole point of it for background uploads.
func TestShadowAuthAcceptsDeviceCredentialWithoutRegistry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	token, err := db.IssueDeviceCredential("dev-1", "user-1")
	if err != nil {
		t.Fatalf("IssueDeviceCredential() error = %v", err)
	}

	stats := NewAuthStats()
	// A verifier whose registry is down: the device credential must not need it.
	v := auth.New(stubLookup{err: errors.New("registry unreachable")}, time.Minute, time.Hour)
	r := gin.New()
	r.Use(ShadowAuth(v, stats, db))
	r.GET("/probe", func(c *gin.Context) {
		status, _ := c.Get(authStatusKey)
		c.JSON(http.StatusOK, gin.H{"status": status, "user": authUserID(c)})
	})

	req := httptest.NewRequest(http.MethodGet, "/probe", nil)
	req.Header.Set("X-Device-Token", token)
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, req)

	var body struct {
		Status string `json:"status"`
		User   string `json:"user"`
	}
	json.Unmarshal(resp.Body.Bytes(), &body)
	if body.Status != AuthDevice {
		t.Errorf("status = %q, want %q", body.Status, AuthDevice)
	}
	if body.User != "user-1" {
		t.Errorf("user = %q, want user-1", body.User)
	}
}

// A revoked or forged device credential must be rejected, not fall through to
// being treated as an anonymous request.
func TestShadowAuthRejectsUnknownDeviceCredential(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	token, _ := db.IssueDeviceCredential("dev-1", "user-1")
	if err := db.RevokeDeviceCredentials("dev-1"); err != nil {
		t.Fatalf("RevokeDeviceCredentials() error = %v", err)
	}

	stats := NewAuthStats()
	r := gin.New()
	r.Use(ShadowAuth(nil, stats, db))
	r.GET("/probe", func(c *gin.Context) {
		status, _ := c.Get(authStatusKey)
		c.JSON(http.StatusOK, gin.H{"status": status})
	})

	req := httptest.NewRequest(http.MethodGet, "/probe", nil)
	req.Header.Set("X-Device-Token", token)
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, req)

	var body struct {
		Status string `json:"status"`
	}
	json.Unmarshal(resp.Body.Bytes(), &body)
	if body.Status != AuthRejected {
		t.Errorf("revoked credential → %q, want %q", body.Status, AuthRejected)
	}
}
