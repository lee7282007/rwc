package pluginhost

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
)

// Kinds of plugin in the list (rwc 核心与插件分层, 插件市场 step 1).
const (
	KindBuiltin = "builtin" // compiled into the node, switched in 设置 › 插件
	KindProcess = "process" // a program installed beside rwc (微信)
	KindWeb     = "web"     // a phone tab app
)

// StateInstalled is a plugin that is installed and runs only when it is
// called on: the process plugins.
const StateInstalled = "installed"

// Source adds plugins that are not built in to the list: each kind of
// external plugin has one. Sources only describe; switching them is their
// own business.
type Source interface {
	List() []Info
}

// ProcessPlugins lists the process plugins installed under Dir
// (<state>/plugins): each one a folder with a manifest.json, as the 微信
// plugin is. A folder whose manifest does not parse, or names another id,
// is left out.
type ProcessPlugins struct{ Dir string }

type processManifest struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"`
}

func (s ProcessPlugins) List() []Info {
	dirs, err := os.ReadDir(s.Dir)
	if err != nil {
		return nil
	}
	var out []Info
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.Dir, d.Name(), "manifest.json"))
		if err != nil {
			continue
		}
		var m processManifest
		if json.Unmarshal(raw, &m) != nil || m.ID != d.Name() {
			continue
		}
		if m.Name == "" {
			m.Name = m.ID
		}
		out = append(out, Info{
			ID:       m.ID,
			Kind:     KindProcess,
			Manifest: Manifest{Name: m.Name, Description: m.Description, Permissions: m.Permissions},
			Version:  m.Version,
			Enabled:  true,
			State:    StateInstalled,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
