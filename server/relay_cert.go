//go:build !lite

package main

import (
	"context"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/relaycert"
	"github.com/lee7282007/rwc/server/remotebackup"
)

// startRelayCertCheck watches the certificate phones see on the relay
// (中转证书到期提醒) — a minute after start, then every six hours — and makes
// it the check /api/system/status reports.
func startRelayCertCheck(ctx context.Context, cfg *config.Config, env map[string]string) *relaycert.Checker {
	c := relaycert.New(relayCertHost(cfg, env))
	relaycert.SetGlobal(c)
	go c.Run(ctx)
	return c
}

// relayCertHost is the relay host:port phones reach away from home: the
// public endpoint this node reports to the registry for them, derived the
// way registerStorageNode derives it.
func relayCertHost(cfg *config.Config, env map[string]string) string {
	tunnelEnv := make(map[string]string, len(env)+1)
	for k, v := range env {
		tunnelEnv[k] = v
	}
	tunnelEnv["REGISTRY_URL"] = cfg.RegistryURL
	rb := remotebackup.ConfigFromEnv(tunnelEnv, cfg.Port, cfg.MobileBackupEnabled)
	return relaycert.TargetFor(rb.PublicAddress, rb.PublicPort)
}
