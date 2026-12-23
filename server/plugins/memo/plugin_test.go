package memo

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/memos"
	"github.com/lee7282007/rwc/server/pluginhost"
)

type switches map[string]bool

func (s switches) PluginEnabled(id string, def bool) bool {
	if v, ok := s[id]; ok {
		return v
	}
	return def
}
func (s switches) SetPluginEnabled(id string, on bool) { s[id] = on }
func (s switches) Save() error                         { return nil }

func waitFor(t *testing.T, h *pluginhost.Host, state string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, i := range h.List() {
			if i.ID == "memo" && i.State == state {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("memo never became %s: %+v", state, h.List())
}

// /api/memos stays where the phone and the relay look for it, and answers
// only while the plugin is on; the switch goes with it.
func TestTheMemosAnswerWhileThePluginIsOn(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { memos.SetEnabled(true) })
	h := pluginhost.New(switches{"memo": false}, nil)
	h.Register(New(func(api *gin.RouterGroup) {
		api.GET("/memos", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"memos": []any{}}) })
	}))
	r := gin.New()
	h.Mount(r.Group("/api"), func(c *gin.Context) { c.Next() })
	get := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/memos", nil))
		return w
	}
	if w := get(); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "plugin_off") {
		t.Fatalf("off: %d %s", w.Code, w.Body)
	}
	if memos.Enabled() {
		t.Fatal("the 备忘录 is on while its plugin is off")
	}
	if err := h.SetEnabled("memo", true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, h, pluginhost.StateRunning)
	if w := get(); w.Code != http.StatusOK || !memos.Enabled() {
		t.Fatalf("on: %d %s, enabled %v", w.Code, w.Body, memos.Enabled())
	}
	if err := h.SetEnabled("memo", false); err != nil {
		t.Fatal(err)
	}
	if w := get(); w.Code != http.StatusNotFound || memos.Enabled() {
		t.Fatalf("off again: %d, enabled %v", w.Code, memos.Enabled())
	}
}

func TestItIsOnByDefault(t *testing.T) {
	t.Cleanup(func() { memos.SetEnabled(true) })
	if m := New(nil).Manifest(); !m.DefaultOn || m.Name != "备忘录" {
		t.Fatalf("manifest: %+v", m)
	}
}
