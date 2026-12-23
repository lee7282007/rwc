package main

import (
	"log"
	"os"
	"path/filepath"
	"runtime"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/mesh"
	"github.com/lee7282007/rwc/server/registry"
)

// meshStateDir holds 主机互联's keys, settings, known_hosts and local socket.
func meshStateDir(cfg *config.Config) string { return filepath.Join(cfg.StateDir(), "mesh") }

// meshOptions describes this node to 主机互联. The account login comes
// from the config each time it is needed, so a refreshed token is used.
func meshOptions(cfg *config.Config, socks string) mesh.Options {
	hostname, _ := os.Hostname()
	return mesh.Options{
		NodeID:   cfg.NodeID,
		Hostname: hostname,
		OS:       runtime.GOOS,
		StateDir: meshStateDir(cfg),
		Control: &mesh.Control{
			BaseURL: cfg.RegistryURL,
			AppKey:  registry.AppKey(),
			Token:   func() string { return cfg.AccessToken },
		},
		ServicePort: cfg.Port,
		SOCKSAddr:   socks,
		Logf:        log.Printf,
	}
}

// startMesh switches 主机互联 on if the owner had it on. It never blocks
// startup: registering waits in the background until the registry knows
// this node.
func startMesh(cfg *config.Config) {
	if cfg.RegistryURL == "" || cfg.NodeID == "" {
		return
	}
	g := mesh.NewManager(meshOptions(cfg, "127.0.0.1:1055"))
	mesh.SetGlobal(g)
	g.Start()
	startClaudeSync(cfg, false)
}

func stopMesh() {
	if g := mesh.Global(); g != nil {
		g.Stop()
	}
}

// runSubcommand handles the commands that are not the node itself:
//
//	rwc-server nc HOST PORT   ssh's ProxyCommand into 主机互联
//	rwc-server mesh …         主机互联 on a computer with no desktop
//
// ok is false for a normal start.
func runSubcommand(args []string) (code int, ok bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "nc":
		cfg := &config.Config{} // StateDir needs no loaded config
		return mesh.RunNC(args[1:], mesh.SocketPathFor(meshStateDir(cfg))), true
	case "mesh":
		return runMeshCommand(args[1:]), true
	case "claude":
		return runClaudeCommand(args[1:]), true
	}
	return 0, false
}
