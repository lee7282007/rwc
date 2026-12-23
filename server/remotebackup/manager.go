package remotebackup

import (
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Config struct {
	Enabled       bool
	Frontend      bool
	SSHBinary     string
	SSHUser       string
	SSHHost       string
	RemoteBind    string
	RemotePort    int
	LocalPort     int
	PublicAddress string
	PublicPort    int
}

type Status struct {
	Enabled       bool   `json:"enabled"`
	Running       bool   `json:"running"`
	State         string `json:"state"`
	PublicAddress string `json:"public_address"`
	PublicPort    int    `json:"public_port"`
	LastError     string `json:"last_error"`
}

type Manager struct {
	mu     sync.Mutex
	cfg    Config
	cmd    *exec.Cmd
	cancel context.CancelFunc
	status Status
}

var global *Manager

func SetGlobal(m *Manager) {
	global = m
}

func GlobalStatus() Status {
	if global == nil {
		return Status{State: "unconfigured"}
	}
	return global.Status()
}

func StopGlobal() {
	if global != nil {
		global.Stop()
	}
}

func ConfigFromEnv(env map[string]string, localPort int, mobileBackupEnabled bool) Config {
	registryURL := envOr(env, "REGISTRY_URL", "https://registry.example.com")
	registryHost, registryPort := registryEndpoint(registryURL)
	publicAddress := envOr(env, "RWC_REMOTE_BACKUP_PUBLIC_ADDRESS", registryHost)
	publicPort := envInt(env, "RWC_REMOTE_BACKUP_PUBLIC_PORT", registryPort)

	return Config{
		Enabled:       mobileBackupEnabled && envOr(env, "RWC_REMOTE_BACKUP_DISABLED", "") != "1",
		Frontend:      envOr(env, "RWC_FRONTEND_ACTIVE", "") == "1",
		SSHBinary:     envOr(env, "RWC_REMOTE_BACKUP_SSH_BIN", "ssh"),
		SSHUser:       envOr(env, "RWC_REMOTE_BACKUP_SSH_USER", "root"),
		SSHHost:       envOr(env, "RWC_REMOTE_BACKUP_SSH_HOST", registryHost),
		RemoteBind:    envOr(env, "RWC_REMOTE_BACKUP_REMOTE_BIND", "172.17.0.1"),
		RemotePort:    envInt(env, "RWC_REMOTE_BACKUP_REMOTE_PORT", 18082),
		LocalPort:     localPort,
		PublicAddress: publicAddress,
		PublicPort:    publicPort,
	}
}

func (c Config) ShouldRun() bool {
	return c.Enabled && c.Frontend && c.SSHHost != "" && c.PublicAddress != "" && c.LocalPort > 0 && c.RemotePort > 0
}

func BuildSSHArgs(c Config) []string {
	return []string{
		"-N",
		"-o", "ExitOnForwardFailure=yes",
		"-o", "ServerAliveInterval=30",
		"-o", "ServerAliveCountMax=3",
		"-R", fmt.Sprintf("%s:%d:127.0.0.1:%d", c.RemoteBind, c.RemotePort, c.LocalPort),
		fmt.Sprintf("%s@%s", c.SSHUser, c.SSHHost),
	}
}

func NewManager(cfg Config) *Manager {
	return &Manager{
		cfg: cfg,
		status: Status{
			Enabled:       cfg.Enabled,
			State:         "stopped",
			PublicAddress: cfg.PublicAddress,
			PublicPort:    cfg.PublicPort,
		},
	}
}

func (m *Manager) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.cmd != nil && m.cmd.Process != nil {
		return nil
	}
	m.status.Enabled = m.cfg.Enabled
	m.status.PublicAddress = m.cfg.PublicAddress
	m.status.PublicPort = m.cfg.PublicPort
	if !m.cfg.ShouldRun() {
		m.status.Running = false
		m.status.State = "disabled"
		if !m.cfg.Frontend {
			m.status.LastError = "foreground app is not active"
		}
		return fmt.Errorf("remote backup tunnel disabled")
	}

	// A previous server instance that died without cleanup (crash, SIGKILL)
	// can leave its ssh child running. That orphan keeps holding the remote
	// bind, so every new tunnel exits immediately with ExitOnForwardFailure.
	killStaleTunnels(m.cfg)

	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, m.cfg.SSHBinary, BuildSSHArgs(m.cfg)...)
	if err := cmd.Start(); err != nil {
		cancel()
		m.status.Running = false
		m.status.State = "error"
		m.status.LastError = err.Error()
		return err
	}

	m.cmd = cmd
	m.cancel = cancel
	m.status.Running = true
	m.status.State = "connected"
	m.status.LastError = ""

	exited := make(chan struct{})
	go m.wait(cmd, exited)
	early := false
	select {
	case <-exited:
		early = true
	case <-time.After(250 * time.Millisecond):
	}
	if early {
		m.status.Running = false
		m.status.State = "error"
		if m.status.LastError == "" {
			m.status.LastError = "remote tunnel exited"
		}
		return fmt.Errorf("remote tunnel exited")
	}
	return nil
}

func (m *Manager) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		m.cancel()
	}
	if m.cmd != nil && m.cmd.Process != nil {
		_ = m.cmd.Process.Kill()
	}
	m.cmd = nil
	m.cancel = nil
	m.status.Running = false
	m.status.State = "stopped"
}

// Hold closes the tunnel and keeps it closed because this node may not have
// it; state says why ("secondary", "waiting").
func (m *Manager) Hold(state string) {
	m.Stop()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.status.State = state
	m.status.LastError = ""
}

func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

func (m *Manager) PublicEndpoint() (string, int) {
	return m.cfg.PublicAddress, m.cfg.PublicPort
}

func (m *Manager) wait(cmd *exec.Cmd, exited chan<- struct{}) {
	err := cmd.Wait()
	close(exited)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cmd != cmd {
		return
	}
	m.cmd = nil
	m.cancel = nil
	m.status.Running = false
	if err != nil {
		m.status.State = "error"
		m.status.LastError = err.Error()
	} else {
		m.status.State = "stopped"
		m.status.LastError = ""
	}
}

// staleTunnelPattern identifies ssh processes carrying exactly our reverse
// forward spec — any match is a leftover twin of this tunnel, never an
// unrelated ssh session.
func staleTunnelPattern(c Config) string {
	return fmt.Sprintf("ssh.*-R %s:%d:127.0.0.1:%d", c.RemoteBind, c.RemotePort, c.LocalPort)
}

func killStaleTunnels(c Config) {
	pkill, err := exec.LookPath("pkill")
	if err != nil {
		return // no pkill (e.g. Windows): nothing to clean this way
	}
	_ = exec.Command(pkill, "-f", staleTunnelPattern(c)).Run()
}

func envOr(env map[string]string, key, fallback string) string {
	if v := strings.TrimSpace(env[key]); v != "" {
		return v
	}
	return fallback
}

func envInt(env map[string]string, key string, fallback int) int {
	if v := strings.TrimSpace(env[key]); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

func registryEndpoint(rawURL string) (string, int) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", 18080
	}
	host := u.Hostname()
	if port, err := strconv.Atoi(u.Port()); err == nil && port > 0 {
		return host, port
	}
	if u.Scheme == "https" {
		return host, 443
	}
	return host, 80
}
