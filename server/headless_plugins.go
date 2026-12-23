package main

import (
	"log"
	"os"
	"path/filepath"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/api"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/pluginhost"
	"github.com/lee7282007/rwc/server/plugins/remote"
	"github.com/lee7282007/rwc/server/storagehealth"
)

// nodeCore is the core as the built-in plugins see it (pluginhost.Core).
type nodeCore struct{ cfg *config.Config }

func (nodeCore) Logf(format string, args ...any) { log.Printf(format, args...) }

func (nodeCore) StorageState() string { return storagehealth.Current().State }

// DataDir is <state>/plugin-data/<id>, on this computer's own disk: a
// plugin's state never waits on the data drive.
func (n nodeCore) DataDir(id string) (string, error) {
	dir := filepath.Join(n.cfg.StateDir(), "plugin-data", id)
	return dir, os.MkdirAll(dir, 0o755)
}

func (n nodeCore) StateDir() string           { return n.cfg.StateDir() }
func (n nodeCore) AccessToken() string        { return n.cfg.AccessToken }
func (n nodeCore) LocalOnly() gin.HandlerFunc { return api.LocalOnly(n.cfg) }
func (n nodeCore) OwnerOnly() gin.HandlerFunc { return api.OwnerOnly(n.cfg) }

// newHeadlessPluginHost is a server's (rwc-server mesh run): only the
// plugins a server has a part in.
func newHeadlessPluginHost(cfg *config.Config) *pluginhost.Host {
	core := nodeCore{cfg}
	h := pluginhost.New(cfg, core)
	h.Register(remote.New(core))
	return h
}
