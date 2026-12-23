package api

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/relaycert"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/thumbnail"
)

// systemStatus answers GET /api/system/status from a fresh node.
func systemStatus(t *testing.T) map[string]any {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("database.Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatalf("storage.New: %v", err)
	}
	sh := &SystemHandler{db: db, store: store, thumbWorker: thumbnail.NewWorker(store, db, 10)}

	r := gin.New()
	r.GET("/api/system/status", sh.Status)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/system/status", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v (%s)", err, w.Body.String())
	}
	return body
}

func TestSystemStatusSaysTheRelayCertIsUnknownBeforeAnyCheck(t *testing.T) {
	relaycert.SetGlobal(nil)
	t.Cleanup(func() { relaycert.SetGlobal(nil) })

	body := systemStatus(t)
	rc, ok := body["relay_cert"].(map[string]any)
	if !ok {
		t.Fatalf("relay_cert = %#v, want an object", body["relay_cert"])
	}
	if rc["level"] != relaycert.LevelUnknown {
		t.Errorf("relay_cert.level = %v, want unknown", rc["level"])
	}
	// The status the desktop and the phone already read keeps its fields.
	if _, ok := body["photo_count"]; !ok {
		t.Error("photo_count missing")
	}
}

func TestSystemStatusCarriesTheLatestRelayCertCheck(t *testing.T) {
	relay := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	t.Cleanup(relay.Close)
	pool := x509.NewCertPool()
	pool.AddCert(relay.Certificate())
	now := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	c := &relaycert.Checker{
		Host:    relay.Listener.Addr().String(),
		RootCAs: pool,
		Now:     func() time.Time { return now },
		Proxy:   func(*http.Request) (*url.URL, error) { return nil, nil },
		Logf:    func(string, ...any) {},
	}
	relaycert.SetGlobal(c)
	t.Cleanup(func() { relaycert.SetGlobal(nil) })
	if st := c.Check(context.Background()); st.Level != relaycert.LevelOK {
		t.Fatalf("check = %q/%q, want ok", st.Level, st.Error)
	}

	rc, ok := systemStatus(t)["relay_cert"].(map[string]any)
	if !ok {
		t.Fatal("relay_cert missing")
	}
	if rc["level"] != relaycert.LevelOK || rc["host"] != c.Host {
		t.Errorf("relay_cert = %v, want level ok for %s", rc, c.Host)
	}
	for _, key := range []string{"checked_at", "not_after", "days_left"} {
		if _, ok := rc[key]; !ok {
			t.Errorf("relay_cert.%s missing: %v", key, rc)
		}
	}
	if _, ok := rc["error"]; ok {
		t.Errorf("relay_cert.error = %v on a good certificate", rc["error"])
	}
}
