package dispatch

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/pluginhost"
)

// testCore admits the owner by X-Owner and the desktop app by X-Local, as
// the node's OwnerOnly and LocalOnly do by credential.
type testCore struct{ dir string }

func (testCore) Logf(string, ...any)              {}
func (testCore) StorageState() string             { return "ok" }
func (c testCore) DataDir(string) (string, error) { return c.dir, nil }
func (c testCore) StateDir() string               { return c.dir }
func (testCore) AccessToken() string              { return "" }
func (testCore) LocalOnly() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetHeader("X-Local") == "" {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "local_only"})
			return
		}
		c.Next()
	}
}
func (testCore) OwnerOnly() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetHeader("X-Owner") == "" && c.GetHeader("X-Local") == "" {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "not_owner"})
			return
		}
		c.Next()
	}
}

type switches map[string]bool

func (s switches) PluginEnabled(id string, def bool) bool {
	if v, ok := s[id]; ok {
		return v
	}
	return def
}
func (s switches) SetPluginEnabled(id string, on bool) { s[id] = on }
func (switches) Save() error                           { return nil }

type echoModel struct{}

func (echoModel) Chat(_ context.Context, msgs []Message, _ []Tool) (Message, error) {
	return Message{Role: "assistant", Content: "收到：" + msgs[len(msgs)-1].Content}, nil
}

type noHosts struct{}

func (noHosts) List() []Host { return nil }

func send(r http.Handler, method, path, who string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	switch who {
	case "owner":
		req.Header.Set("X-Owner", "1")
	case "local":
		req.Header.Set("X-Local", "1")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// TestTheOldAddressFollowsTheSwitch: the phone keeps calling /api/dispatch;
// it answers plugin_off while 调度助手 is off, and the assistant is not
// running then.
func TestTheOldAddressFollowsTheSwitch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	core := testCore{dir: t.TempDir()}
	h := pluginhost.New(switches{"dispatch": false}, core)
	h.Register(NewPlugin(core, 18081))
	r := gin.New()
	h.Mount(r.Group("/api"), core.LocalOnly())
	h.StartAll()
	t.Cleanup(h.StopAll)
	for _, p := range []string{"/api/dispatch", "/api/dispatch/settings", "/api/x/dispatch"} {
		if w := send(r, http.MethodGet, p, "owner", nil); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "plugin_off") {
			t.Fatalf("%s while off: %d %s", p, w.Code, w.Body)
		}
	}
	if Global() != nil {
		t.Fatal("the assistant runs with the plugin off")
	}

	if err := h.SetEnabled("dispatch", true); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for Global() == nil {
		if time.Now().After(deadline) {
			t.Fatal("switching on did not start the assistant")
		}
		time.Sleep(5 * time.Millisecond)
	}
	for _, p := range []string{"/api/dispatch", "/api/x/dispatch"} {
		if w := send(r, http.MethodGet, p, "owner", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ready":false`) {
			t.Fatalf("%s while on: %d %s", p, w.Code, w.Body)
		}
	}
	if err := h.SetEnabled("dispatch", false); err != nil {
		t.Fatal(err)
	}
	if Global() != nil {
		t.Fatal("switching off left the assistant running")
	}
}

func newNode(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	settings := NewSettingsStore(dir)
	d, err := New(Options{Dir: dir, LLM: echoModel{}, Hosts: noHosts{}, Settings: settings.Get})
	if err != nil {
		t.Fatal(err)
	}
	SetGlobal(&Node{D: d, Settings: settings})
	t.Cleanup(func() {
		SetGlobal(nil)
		d.Close()
	})
	r := gin.New()
	NewPlugin(testCore{dir: dir}, 18081).LegacyRoutes(r.Group("/api"))
	return r
}

func TestDispatchIsTheOwnersAndItsKeyIsSetOnlyHere(t *testing.T) {
	r := newNode(t)
	if w := send(r, http.MethodGet, "/api/dispatch", "", nil); w.Code != http.StatusForbidden {
		t.Fatalf("not the owner: %d", w.Code)
	}
	key := map[string]any{"api_key": "sk-secret-key-123456"}
	if w := send(r, http.MethodPut, "/api/dispatch/settings", "owner", key); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "local_only") {
		t.Fatalf("key from the phone: %d %s", w.Code, w.Body)
	}
	w := send(r, http.MethodPut, "/api/dispatch/settings", "local", key)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "secret") || !strings.Contains(w.Body.String(), `"has_key":true`) {
		t.Fatalf("key here: %d %s", w.Code, w.Body)
	}
	if w := send(r, http.MethodGet, "/api/dispatch/settings", "owner", nil); strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("the phone saw the key: %s", w.Body)
	}

	w = send(r, http.MethodPost, "/api/dispatch/messages", "owner", map[string]any{"command_id": "c1", "text": "你好"})
	if w.Code != http.StatusOK {
		t.Fatalf("post: %d %s", w.Code, w.Body)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		w = send(r, http.MethodGet, "/api/dispatch?after=0&v=-1&wait=1", "owner", nil)
		if strings.Contains(w.Body.String(), "收到：你好") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no answer: %s", w.Body)
}
