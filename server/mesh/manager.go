package mesh

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// Manager keeps this host's 主机互联 switched on or off as the owner chose,
// and survives the switch being flipped: a Mesh lives only while on.
type Manager struct {
	opts Options

	mu       sync.Mutex
	settings Settings
	mesh     *Mesh
	startErr string
}

func settingsPath(stateDir string) string { return filepath.Join(stateDir, "settings.json") }

// LoadSettings reads the saved settings.
//
// With nothing saved yet the network is on, as with Tailscale: a host
// signed in to the account joins its network by itself. SSH stays off
// until the owner allows it. Switching off is saved and kept.
func LoadSettings(stateDir string) Settings {
	s := Settings{Enabled: true, Ports: []int{}}
	if data, err := os.ReadFile(settingsPath(stateDir)); err == nil {
		s = Settings{}
		_ = json.Unmarshal(data, &s)
	}
	return s
}

// SaveSettings writes the settings for the next start, without starting
// anything (`mesh up` saves them for the service that runs the network).
func SaveSettings(stateDir string, s Settings) error {
	if s.Ports == nil {
		s.Ports = []int{}
	}
	data, _ := json.MarshalIndent(s, "", "  ")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(settingsPath(stateDir), data, 0o600)
}

// NewManager reads the saved settings. Nothing starts until Start.
func NewManager(opts Options) *Manager {
	return &Manager{opts: opts, settings: LoadSettings(opts.StateDir)}
}

// Start switches the network on if the owner had it on.
func (g *Manager) Start() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.settings.Enabled && g.mesh == nil {
		g.startLocked()
	}
}

func (g *Manager) startLocked() {
	m, err := Start(g.opts, g.settings)
	if err != nil {
		g.startErr = err.Error()
		g.opts.Logf("mesh: start: %v", err)
		return
	}
	m.mu.Lock()
	m.setDesktop = g.SetDesktop
	m.mu.Unlock()
	g.mesh, g.startErr = m, ""
}

// Stop closes the network for shutdown; the setting stays on.
func (g *Manager) Stop() {
	g.mu.Lock()
	m := g.mesh
	g.mesh = nil
	g.mu.Unlock()
	if m != nil {
		m.Close()
	}
}

// Settings returns what the owner chose.
func (g *Manager) Settings() Settings {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.settings
}

// Update saves new settings and applies them: switching on joins the
// network, switching off leaves it (the host keeps its address).
func (g *Manager) Update(s Settings) error {
	if s.Ports == nil {
		s.Ports = []int{}
	}
	for _, p := range s.Ports {
		if p <= 0 || p > 65535 {
			return errors.New("端口要在 1 到 65535 之间")
		}
	}
	if len(s.Ports) > 30 {
		return errors.New("开放的端口太多")
	}
	g.mu.Lock()
	s.SSHAsked = s.SSHAsked || g.settings.SSHAsked || s.SSH
	s.DesktopAsked = s.DesktopAsked || g.settings.DesktopAsked || s.Desktop
	g.mu.Unlock()
	if err := SaveSettings(g.opts.StateDir, s); err != nil {
		return err
	}

	g.mu.Lock()
	was := g.settings
	// Once asked (or switched on), SSH is never asked about again.
	s.SSHAsked = s.SSHAsked || was.SSHAsked || s.SSH
	s.DesktopAsked = s.DesktopAsked || was.DesktopAsked || s.Desktop
	g.settings = s
	m := g.mesh
	switch {
	case s.Enabled && m == nil:
		g.startLocked()
		g.mu.Unlock()
	case !s.Enabled && m != nil:
		g.mesh = nil
		g.mu.Unlock()
		m.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := g.opts.Control.Leave(ctx, g.opts.NodeID); err != nil {
			g.opts.Logf("mesh: leave: %v", err)
		}
	case m != nil && (was.SSH != s.SSH || was.Desktop != s.Desktop || !sameInts(was.Ports, s.Ports)):
		g.mu.Unlock()
		m.UpdateSettings(s)
	default:
		g.mu.Unlock()
	}
	return nil
}

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Status reports the network as this host sees it.
func (g *Manager) Status() Status {
	g.mu.Lock()
	m, s, startErr := g.mesh, g.settings, g.startErr
	g.mu.Unlock()
	if m == nil {
		st := Status{State: "off", Settings: s, Endpoints: []string{}, Peers: []PeerStatus{}}
		if s.Enabled {
			st.State, st.Error = "error", startErr
		}
		return st
	}
	return m.Status()
}

// ErrOff: 主机互联 is switched off on this host.
var ErrOff = errors.New("这台电脑没有打开主机互联")

// Dial reaches a port on a host of the network.
func (g *Manager) Dial(ctx context.Context, host string, port int) (net.Conn, error) {
	g.mu.Lock()
	m := g.mesh
	g.mu.Unlock()
	if m == nil {
		return nil, ErrOff
	}
	return m.Dial(ctx, host, port)
}

// LookupJoin and AnswerJoin let this computer approve a server that asked
// to join with a code (`rwc-server mesh up --code`), with this
// computer's account login.
func (g *Manager) LookupJoin(ctx context.Context, code string) (*JoinRequest, error) {
	return g.opts.Control.LookupJoin(ctx, code)
}

func (g *Manager) AnswerJoin(ctx context.Context, code string, approve bool) error {
	return g.opts.Control.AnswerJoin(ctx, code, approve)
}

// SetPrimary makes a host of the account (this one when nodeID is "")
// its 主节点.
func (g *Manager) SetPrimary(ctx context.Context, nodeID string) error {
	if nodeID == "" {
		nodeID = g.opts.NodeID
	}
	return g.opts.Control.SetPrimary(ctx, nodeID)
}

// Mesh returns the running network, or nil when switched off.
func (g *Manager) Mesh() *Mesh {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.mesh
}

// SocketPathFor is the local socket `rwc-server nc` uses. Unix socket
// paths are limited to about 100 bytes (Windows too); a state directory
// deeper than that gets a short path in the temp folder instead.
//
// On Windows it is always in the user's temp folder: AF_UNIX sockets under
// AppData\Roaming bound but refused every connection ("invalid
// argument"), and a killed node's socket file there could not even be
// deleted, while the temp folder works.
func SocketPathFor(stateDir string) string {
	p := filepath.Join(stateDir, "mesh.sock")
	if len(p) <= 100 && runtime.GOOS != "windows" {
		return p
	}
	sum := sha256.Sum256([]byte(stateDir))
	return filepath.Join(os.TempDir(), "rwc-mesh-"+hex.EncodeToString(sum[:4])+".sock")
}

// SocketPath and KnownHostsPath are where ssh finds the network.
func (g *Manager) SocketPath() string     { return SocketPathFor(g.opts.StateDir) }
func (g *Manager) KnownHostsPath() string { return filepath.Join(g.opts.StateDir, "known_hosts") }

var (
	globalMu sync.Mutex
	global   *Manager
)

// SetGlobal makes the node's manager reachable from the API handlers.
func SetGlobal(g *Manager) {
	globalMu.Lock()
	global = g
	globalMu.Unlock()
}

// Global returns the node's manager, or nil before the node set it up.
func Global() *Manager {
	globalMu.Lock()
	defer globalMu.Unlock()
	return global
}
