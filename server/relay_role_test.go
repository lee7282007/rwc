//go:build !lite

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/mesh"
	"github.com/lee7282007/rwc/server/registry"
	"github.com/lee7282007/rwc/server/remotebackup"
)

type fakeMeta map[string]string

func (f fakeMeta) Meta(k string) (string, error) { return f[k], nil }
func (f fakeMeta) SetMeta(k, v string) error     { f[k] = v; return nil }

func TestOnlyThePrimaryOpensTheRelayTunnel(t *testing.T) {
	withPrimary := []mesh.PeerStatus{{Role: "secondary"}, {Role: "primary"}} // offline still counts
	for _, c := range []struct {
		name, last string
		st         mesh.Status
		want       relayRole
		saved      string
	}{
		{"primary", "", mesh.Status{State: "running", Role: "primary"}, relayPrimary, "primary"},
		{"primary is another, offline computer", "", mesh.Status{State: "running", Role: "secondary", Peers: withPrimary}, relayOther, "secondary"},
		{"demoted", "primary", mesh.Status{State: "running", Role: "secondary", Peers: withPrimary}, relayOther, "secondary"},
		{"promoted", "secondary", mesh.Status{State: "running", Role: "primary"}, relayPrimary, "primary"},
		{"no primary chosen", "", mesh.Status{State: "running", Role: "secondary"}, relayPrimary, "primary"},
		{"map not here yet", "", mesh.Status{State: "starting"}, relayWait, ""},
		{"running before the first map", "", mesh.Status{State: "running"}, relayWait, ""},
		{"primary restarting", "primary", mesh.Status{State: "starting"}, relayPrimary, "primary"},
		{"primary with a broken mesh", "primary", mesh.Status{State: "error"}, relayPrimary, "primary"},
		{"secondary restarting", "secondary", mesh.Status{State: "starting"}, relayOther, "secondary"},
		{"secondary with the mesh off", "secondary", mesh.Status{State: "off"}, relayOther, "secondary"},
		{"single computer without the mesh", "", mesh.Status{State: "off"}, relayPrimary, ""},
	} {
		meta := fakeMeta{}
		if c.last != "" {
			meta[relayRoleKey] = c.last
		}
		if got := decideRelayRole(c.st, meta); got != c.want {
			t.Errorf("%s: role %d, want %d", c.name, got, c.want)
		}
		if meta[relayRoleKey] != c.saved {
			t.Errorf("%s: remembered %q, want %q", c.name, meta[relayRoleKey], c.saved)
		}
	}
}

// The tunnel program runs on the 主节点 only, and stops when the role moves.
func TestReachabilityTunnelsOnlyForThePrimary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script")
	}
	var reports []string
	var mu sync.Mutex
	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		reports = append(reports, r.URL.Path+" "+string(body))
		mu.Unlock()
		_, _ = w.Write([]byte(`{}`))
	}))
	defer reg.Close()
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	ssh := filepath.Join(dir, "fake-tunnel")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\necho x >> '"+started+"'\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{NodeID: "n", RegistryURL: reg.URL, MobileBackupEnabled: true}
	// Ports of its own: Start ends leftovers of the same forward.
	tc := remotebackup.Config{Enabled: true, Frontend: true, SSHBinary: ssh, SSHUser: "u", SSHHost: "h.invalid",
		RemoteBind: "127.9.9.9", RemotePort: 1, LocalPort: 2, PublicAddress: "relay.invalid", PublicPort: 443}
	tunnel := remotebackup.NewManager(tc)
	defer tunnel.Stop()
	rc := registry.NewClient(reg.URL)

	for _, role := range []relayRole{relayWait, relayOther} {
		reportReachability(cfg, rc, tunnel, tc, role)
		if _, err := os.Stat(started); err == nil {
			t.Fatalf("role %s opened the tunnel", role)
		}
		if st := tunnel.Status(); st.Running || st.State != role.String() {
			t.Fatalf("role %s: status %+v", role, st)
		}
	}
	mu.Lock()
	for _, r := range reports {
		if strings.Contains(r, "relay.invalid") {
			t.Errorf("a node without the tunnel reported the relay's address: %s", r)
		}
	}
	mu.Unlock()

	reportReachability(cfg, rc, tunnel, tc, relayPrimary)
	if !tunnel.Status().Running {
		t.Fatalf("the primary has no tunnel: %+v", tunnel.Status())
	}
	reportReachability(cfg, rc, tunnel, tc, relayOther)
	if tunnel.Status().Running {
		t.Fatal("the tunnel stayed up after the role moved")
	}
}
