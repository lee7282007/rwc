package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

type fakeSettings struct {
	mu    sync.Mutex
	on    map[string]bool
	saves int
}

func (s *fakeSettings) PluginEnabled(id string, def bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.on[id]; ok {
		return v
	}
	return def
}

func (s *fakeSettings) SetPluginEnabled(id string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.on == nil {
		s.on = map[string]bool{}
	}
	s.on[id] = on
}

func (s *fakeSettings) Save() error { s.mu.Lock(); s.saves++; s.mu.Unlock(); return nil }

type fakeCore struct{}

func (fakeCore) Logf(string, ...any)               {}
func (fakeCore) StorageState() string              { return "ok" }
func (fakeCore) DataDir(id string) (string, error) { return "/tmp/" + id, nil }
func (fakeCore) StateDir() string                  { return "/tmp" }
func (fakeCore) AccessToken() string               { return "" }
func (fakeCore) LocalOnly() gin.HandlerFunc        { return func(c *gin.Context) { c.Next() } }
func (fakeCore) OwnerOnly() gin.HandlerFunc        { return func(c *gin.Context) { c.Next() } }

type fake struct {
	id        string
	man       Manifest
	startErr  error
	starts    atomic.Int64
	stops     atomic.Int64
	ctxDone   atomic.Bool
	panicPath string
}

func (f *fake) ID() string         { return f.id }
func (f *fake) Manifest() Manifest { return f.man }
func (f *fake) Routes(g *gin.RouterGroup) {
	g.GET("/hello", func(c *gin.Context) { c.String(http.StatusOK, "hello from "+f.id) })
	g.GET("/boom", func(c *gin.Context) { panic("boom") })
}
func (f *fake) Start(ctx context.Context, core Core) error {
	f.starts.Add(1)
	go func() { <-ctx.Done(); f.ctxDone.Store(true) }()
	return f.startErr
}
func (f *fake) Stop(context.Context) error { f.stops.Add(1); return nil }
func (f *fake) Health() Health             { return Health{Status: "ok", Detail: "fine"} }

func newHost(t *testing.T, ps ...Plugin) (*Host, *gin.Engine, *fakeSettings) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	s := &fakeSettings{}
	h := New(s, fakeCore{})
	for _, p := range ps {
		h.Register(p)
	}
	r := gin.New()
	api := r.Group("/api")
	h.Mount(api, func(c *gin.Context) {
		if c.GetHeader("X-Local") != "1" {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.Next()
	})
	return h, r, s
}

func do(r *gin.Engine, method, url, body string, local bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if local {
		req.Header.Set("X-Local", "1")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func waitState(t *testing.T, h *Host, id, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		for _, i := range h.List() {
			if i.ID == id && i.State == want {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never became %s: %+v", id, want, h.List())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestAPluginThatIsOffAnswersPluginOffAndIsNotStarted(t *testing.T) {
	p := &fake{id: "desk", man: Manifest{Name: "远程桌面"}}
	h, r, _ := newHost(t, p)
	h.StartAll()
	w := do(r, http.MethodGet, "/api/x/desk/hello", "", false)
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "plugin_off") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if p.starts.Load() != 0 {
		t.Fatal("an off plugin was started")
	}
}

func TestSwitchingOnAndOffWithoutARestart(t *testing.T) {
	p := &fake{id: "desk", man: Manifest{Name: "远程桌面"}}
	h, r, s := newHost(t, p)
	h.StartAll()

	if w := do(r, http.MethodPut, "/api/x/desk/enabled", `{"enabled":true}`, false); w.Code != http.StatusForbidden {
		t.Fatalf("a switch from off this computer: %d", w.Code)
	}
	if w := do(r, http.MethodPut, "/api/x/desk/enabled", `{"enabled":true}`, true); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	waitState(t, h, "desk", StateRunning)
	if w := do(r, http.MethodGet, "/api/x/desk/hello", "", false); w.Code != http.StatusOK || w.Body.String() != "hello from desk" {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if s.saves != 1 || !s.PluginEnabled("desk", false) {
		t.Fatal("the switch was not saved")
	}

	if w := do(r, http.MethodPut, "/api/x/desk/enabled", `{"enabled":false}`, true); w.Code != http.StatusOK {
		t.Fatalf("%d", w.Code)
	}
	if p.stops.Load() != 1 || !p.ctxDone.Load() && !waitTrue(&p.ctxDone) {
		t.Fatalf("stops=%d ctx done=%v", p.stops.Load(), p.ctxDone.Load())
	}
	if w := do(r, http.MethodGet, "/api/x/desk/hello", "", false); w.Code != http.StatusNotFound {
		t.Fatalf("after off: %d", w.Code)
	}
}

func waitTrue(b *atomic.Bool) bool {
	for i := 0; i < 200; i++ {
		if b.Load() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

func TestAPluginThatFailsToStartFailsAlone(t *testing.T) {
	bad := &fake{id: "bad", man: Manifest{Name: "坏的", DefaultOn: true}, startErr: errors.New("no model")}
	good := &fake{id: "good", man: Manifest{Name: "好的", DefaultOn: true}}
	h, r, _ := newHost(t, bad, good)
	h.StartAll()
	waitState(t, h, "bad", StateFailed)
	waitState(t, h, "good", StateRunning)
	w := do(r, http.MethodGet, "/api/x/bad/hello", "", false)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "no model") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if w := do(r, http.MethodGet, "/api/x/good/hello", "", false); w.Code != http.StatusOK {
		t.Fatalf("the good one: %d", w.Code)
	}
}

func TestAPanicInAHandlerStopsOnlyThatPlugin(t *testing.T) {
	a := &fake{id: "a", man: Manifest{Name: "A", DefaultOn: true}}
	b := &fake{id: "b", man: Manifest{Name: "B", DefaultOn: true}}
	h, r, _ := newHost(t, a, b)
	h.StartAll()
	waitState(t, h, "a", StateRunning)
	waitState(t, h, "b", StateRunning)
	if w := do(r, http.MethodGet, "/api/x/a/boom", "", false); w.Code != http.StatusInternalServerError {
		t.Fatalf("%d", w.Code)
	}
	waitState(t, h, "a", StateFailed)
	if w := do(r, http.MethodGet, "/api/x/b/hello", "", false); w.Code != http.StatusOK {
		t.Fatalf("b after a's panic: %d", w.Code)
	}
	// Switching it on again brings it back.
	if err := h.SetEnabled("a", true); err != nil {
		t.Fatal(err)
	}
	waitState(t, h, "a", StateRunning)
}

func TestAPanicInStartIsAFailedStart(t *testing.T) {
	p := &panicky{fake{id: "p", man: Manifest{Name: "P", DefaultOn: true}}}
	h, _, _ := newHost(t, p)
	h.StartAll()
	waitState(t, h, "p", StateFailed)
}

type panicky struct{ fake }

func (p *panicky) Start(context.Context, Core) error { panic("nil map") }

func TestTheListSaysWhatEachPluginIs(t *testing.T) {
	on := &fake{id: "on", man: Manifest{Name: "开着的", Description: "d", Permissions: []string{"exec"}, DefaultOn: true}}
	other := &fake{id: "win", man: Manifest{Name: "只在 Windows", Platforms: []string{"plan9"}}}
	h, r, _ := newHost(t, on, other)
	h.StartAll()
	waitState(t, h, "on", StateRunning)
	if w := do(r, http.MethodGet, "/api/x", "", false); w.Code != http.StatusForbidden {
		t.Fatalf("the list from elsewhere: %d", w.Code)
	}
	w := do(r, http.MethodGet, "/api/x", "", true)
	var body struct{ Plugins []Info }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Plugins) != 2 || body.Plugins[0].ID != "on" || !body.Plugins[0].Enabled ||
		body.Plugins[0].Health == nil || body.Plugins[0].Permissions[0] != "exec" {
		t.Fatalf("%+v", body.Plugins)
	}
	if body.Plugins[1].State != StateUnsupported || body.Plugins[1].Enabled {
		t.Fatalf("%+v", body.Plugins[1])
	}
	if err := h.SetEnabled("win", true); err == nil {
		t.Fatal("an unsupported plugin was switched on")
	}
	h.StopAll()
	if on.stops.Load() != 1 {
		t.Fatal("StopAll did not stop it")
	}
}
