package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/storage"
)

func homeZoneConfigRouter(t *testing.T) (*gin.Engine, *config.Config) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("RWC_STATE_DIR", t.TempDir())
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatalf("storage.New: %v", err)
	}
	cfg := &config.Config{Port: 18081}
	h := &ConfigHandler{cfg: cfg, store: store}
	r := gin.New()
	r.PUT("/api/config", h.Update)
	r.GET("/api/config", h.Get)
	return r, cfg
}

func configCall(t *testing.T, r *gin.Engine, method, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	var got map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	return rec.Code, got
}

// The desktop settings page reads and changes the home zone through the
// config API it already uses.
func TestConfigHomeTimeZone(t *testing.T) {
	r, cfg := homeZoneConfigRouter(t)

	if code, got := configCall(t, r, http.MethodGet, ""); code != http.StatusOK || got["home_time_zone"] != "Asia/Shanghai" {
		t.Fatalf("GET = %d home_time_zone %v, want the default Asia/Shanghai", code, got["home_time_zone"])
	}

	code, got := configCall(t, r, http.MethodPut, `{"home_time_zone":"Asia/Tokyo"}`)
	if code != http.StatusOK || got["home_time_zone"] != "Asia/Tokyo" {
		t.Fatalf("PUT Asia/Tokyo = %d %v", code, got)
	}
	if cfg.HomeLocation().String() != "Asia/Tokyo" {
		t.Errorf("node's home zone = %v, want Asia/Tokyo", cfg.HomeLocation())
	}
	if got := config.Load().HomeLocation().String(); got != "Asia/Tokyo" {
		t.Errorf("saved home zone = %q, want Asia/Tokyo", got)
	}

	code, got = configCall(t, r, http.MethodPut, `{"home_time_zone":"Mars/Olympus_Mons","wechat_sync_enabled":true}`)
	if code != http.StatusBadRequest {
		t.Fatalf("PUT an unknown zone = %d %v, want 400", code, got)
	}
	if cfg.HomeLocation().String() != "Asia/Tokyo" || cfg.WechatSyncEnabled {
		t.Errorf("a rejected request changed the config: zone %v, wechat %v", cfg.HomeLocation(), cfg.WechatSyncEnabled)
	}
}

// The config response carries the home zone's offsets, so the desktop app
// can show capture times there without a zone database of its own.
func TestConfigCarriesTheHomeZonesOffsets(t *testing.T) {
	r, _ := homeZoneConfigRouter(t)
	check := func(got map[string]any, at time.Time, want float64) {
		t.Helper()
		raw, ok := got["home_time_zone_offsets"].([]any)
		if !ok || len(raw) == 0 {
			t.Fatalf("home_time_zone_offsets = %v", got["home_time_zone_offsets"])
		}
		off, found := 0.0, false
		for _, e := range raw {
			pair := e.([]any)
			if pair[0].(float64) > float64(at.Unix()) {
				break
			}
			off, found = pair[1].(float64), true
		}
		if !found || off != want {
			t.Errorf("offset at %v = %v (found %v), want %v", at, off, found, want)
		}
	}
	_, got := configCall(t, r, http.MethodGet, "")
	check(got, time.Date(2026, 7, 30, 6, 26, 42, 0, time.UTC), 8*3600)
	check(got, time.Date(1988, 7, 1, 0, 0, 0, 0, time.UTC), 9*3600) // China's summer time

	_, got = configCall(t, r, http.MethodPut, `{"home_time_zone":"Europe/London"}`)
	check(got, time.Date(2026, 7, 30, 6, 26, 42, 0, time.UTC), 3600)
	check(got, time.Date(2026, 1, 30, 6, 26, 42, 0, time.UTC), 0)
}
