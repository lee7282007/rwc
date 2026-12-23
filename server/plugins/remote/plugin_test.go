package remote

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/mesh"
	"github.com/lee7282007/rwc/server/pluginhost"
)

type testCore struct{ dir string }

func (testCore) Logf(string, ...any)              {}
func (testCore) StorageState() string             { return "ok" }
func (c testCore) DataDir(string) (string, error) { return c.dir, nil }
func (c testCore) StateDir() string               { return c.dir }
func (testCore) AccessToken() string              { return "" }
func (testCore) LocalOnly() gin.HandlerFunc       { return func(c *gin.Context) { c.Next() } }
func (testCore) OwnerOnly() gin.HandlerFunc       { return func(c *gin.Context) { c.Next() } }

type switches map[string]bool

func (s switches) PluginEnabled(id string, def bool) bool {
	if v, ok := s[id]; ok {
		return v
	}
	return def
}
func (s switches) SetPluginEnabled(id string, on bool) { s[id] = on }
func (switches) Save() error                           { return nil }

// TestTheOldAddressesFollowTheSwitch: the desktop and the phone keep
// calling /api/mesh/rustdesk, /api/mesh/desktop and /api/terminal/ws; they
// answer plugin_off while 远程桌面与终端 is off, and 主机互联 offers no
// screen port then.
func TestTheOldAddressesFollowTheSwitch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	core := testCore{dir: t.TempDir()}
	sw := switches{"remote": false}
	h := pluginhost.New(sw, core)
	h.Register(New(core))
	r := gin.New()
	h.Mount(r.Group("/api"), core.LocalOnly())
	h.StartAll()
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	for _, p := range []string{"/api/mesh/rustdesk", "/api/mesh/desktop", "/api/terminal/ws", "/api/x/remote/rustdesk", "/api/mesh/rustdesk/password"} {
		if w := get(p); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "plugin_off") {
			t.Fatalf("%s while off: %d %s", p, w.Code, w.Body.String())
		}
	}
	if mesh.DesktopAvailable() {
		t.Fatal("the screen port is offered with the plugin off")
	}

	if err := h.SetEnabled("remote", true); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !mesh.DesktopAvailable() {
		if time.Now().After(deadline) {
			t.Fatal("switching on did not offer the port")
		}
		time.Sleep(5 * time.Millisecond)
	}
	for _, p := range []string{"/api/mesh/rustdesk", "/api/x/remote/rustdesk"} {
		if w := get(p); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"version"`) {
			t.Fatalf("%s while on: %d %s", p, w.Code, w.Body.String())
		}
	}
	// No 主机互联 in this test: the route is reached and says so.
	if w := get("/api/mesh/desktop"); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "not_ready") {
		t.Fatalf("desktop: %d %s", w.Code, w.Body.String())
	}
	if err := h.SetEnabled("remote", false); err != nil {
		t.Fatal(err)
	}
	if mesh.DesktopAvailable() {
		t.Fatal("switching off left the port offered")
	}
}
