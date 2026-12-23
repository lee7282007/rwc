package remotebackup

import (
	"os/exec"
	"reflect"
	"testing"
)

func TestConfigFromEnvRequiresForegroundApp(t *testing.T) {
	cfg := ConfigFromEnv(map[string]string{
		"REGISTRY_URL": "http://203.0.113.10:18080",
	}, 18081, true)

	if cfg.ShouldRun() {
		t.Fatal("remote backup tunnel must not run without foreground app marker")
	}
}

func TestConfigFromEnvBuildsPublicEndpointFromRegistry(t *testing.T) {
	cfg := ConfigFromEnv(map[string]string{
		"RWC_FRONTEND_ACTIVE": "1",
		"REGISTRY_URL":        "https://registry.example.com",
	}, 18081, true)

	if !cfg.ShouldRun() {
		t.Fatal("expected enabled foreground config to run")
	}
	if cfg.PublicAddress != "registry.example.com" || cfg.PublicPort != 443 {
		t.Fatalf("unexpected public endpoint %s:%d", cfg.PublicAddress, cfg.PublicPort)
	}
	if cfg.SSHHost != "registry.example.com" {
		t.Fatalf("unexpected ssh host %q", cfg.SSHHost)
	}
}

func TestBuildSSHArgsCreatesReverseTunnelToLocalServer(t *testing.T) {
	cfg := Config{
		SSHUser:    "root",
		SSHHost:    "203.0.113.10",
		RemoteBind: "172.17.0.1",
		RemotePort: 18082,
		LocalPort:  18091,
	}

	got := BuildSSHArgs(cfg)
	want := []string{
		"-N",
		"-o", "ExitOnForwardFailure=yes",
		"-o", "ServerAliveInterval=30",
		"-o", "ServerAliveCountMax=3",
		"-R", "172.17.0.1:18082:127.0.0.1:18091",
		"root@203.0.113.10",
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args mismatch\nwant: %#v\n got: %#v", want, got)
	}
}

func TestStaleTunnelPatternMatchesOnlyOwnForwardSpec(t *testing.T) {
	cfg := Config{
		RemoteBind: "172.17.0.1",
		RemotePort: 18082,
		LocalPort:  18081,
	}

	got := staleTunnelPattern(cfg)
	want := "ssh.*-R 172.17.0.1:18082:127.0.0.1:18081"
	if got != want {
		t.Fatalf("staleTunnelPattern() = %q, want %q", got, want)
	}
}

func TestHoldClosesTheTunnelAndSaysWhy(t *testing.T) {
	m := NewManager(Config{Enabled: true, Frontend: true, SSHBinary: "sleep-not-used", SSHHost: "h", PublicAddress: "h", LocalPort: 1, RemotePort: 1})
	// A tunnel that is up, standing in for ssh.
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Skip("no sleep on this system")
	}
	m.cmd = cmd
	m.status.Running = true
	m.Hold("secondary")
	if st := m.Status(); st.Running || st.State != "secondary" || st.LastError != "" {
		t.Fatalf("status after Hold: %+v", st)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("the tunnel process was not ended")
	}
}
