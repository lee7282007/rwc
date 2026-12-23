package pluginhost

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeManifest(t *testing.T, dir, folder, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, folder), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, folder, "manifest.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestProcessPluginsAreTheFoldersWithAManifest(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, "wechat", `{"id":"wechat","name":"微信","version":"1.0.0","helpers":{"keys":"bin/rwc-wxkey"}}`)
	writeManifest(t, dir, "other", `{"id":"not-other"}`)
	writeManifest(t, dir, "broken", `{`)
	got := ProcessPlugins{Dir: dir}.List()
	if len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
	p := got[0]
	if p.ID != "wechat" || p.Kind != KindProcess || p.Name != "微信" || p.Version != "1.0.0" || p.State != StateInstalled || p.Switchable {
		t.Fatalf("wechat: %+v", p)
	}
	if (ProcessPlugins{Dir: filepath.Join(dir, "none")}).List() != nil {
		t.Fatal("a missing folder lists something")
	}
}

func TestTheListHasEveryKind(t *testing.T) {
	on := &fake{id: "on", man: Manifest{Name: "开着的", DefaultOn: true}}
	h, r, _ := newHost(t, on)
	dir := t.TempDir()
	writeManifest(t, dir, "wechat", `{"id":"wechat","name":"微信"}`)
	h.AddSource(ProcessPlugins{Dir: dir})
	h.AddSource(brokenSource{})
	h.StartAll()
	waitState(t, h, "on", StateRunning)
	list := h.List()
	if len(list) != 2 || list[0].Kind != KindBuiltin || !list[0].Switchable || list[1].Kind != KindProcess || list[1].ID != "wechat" {
		t.Fatalf("list: %+v", list)
	}
	// Only built-in plugins have a switch.
	if w := do(r, http.MethodPut, "/api/x/wechat/enabled", `{"enabled":false}`, true); w.Code == http.StatusOK {
		t.Fatalf("switched a process plugin: %d %s", w.Code, w.Body)
	}
	if w := do(r, http.MethodGet, "/api/x", "", true); !strings.Contains(w.Body.String(), `"kind":"process"`) {
		t.Fatalf("GET /api/x: %s", w.Body)
	}
}

// brokenSource is a broken source: the list goes on without it.
type brokenSource struct{}

func (brokenSource) List() []Info { panic("broken source") }
