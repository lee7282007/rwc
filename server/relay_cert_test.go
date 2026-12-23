package main

import (
	"context"
	"testing"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/relaycert"
)

func TestRelayCertHostIsThePublicEndpointPhonesReach(t *testing.T) {
	cases := []struct {
		name     string
		registry string
		env      map[string]string
		want     string
	}{
		{
			// What the desktop app starts the node with.
			name:     "desktop app",
			registry: "http://203.0.113.10:18080",
			env: map[string]string{
				"RWC_REMOTE_BACKUP_PUBLIC_ADDRESS": "registry.example.com",
				"RWC_REMOTE_BACKUP_PUBLIC_PORT":    "443",
			},
			want: "registry.example.com:443",
		},
		{
			name:     "https registry",
			registry: "https://relay.example.com",
			env:      map[string]string{},
			want:     "relay.example.com:443",
		},
		{
			// A node started on its own with the plain-http registry address:
			// phones still reach the relay over https at the default host.
			name:     "plain-http registry",
			registry: "http://203.0.113.10:18080",
			env:      map[string]string{},
			want:     relaycert.DefaultHost,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{RegistryURL: tc.registry, Port: 18081, MobileBackupEnabled: true}
			if got := relayCertHost(cfg, tc.env); got != tc.want {
				t.Errorf("relayCertHost = %q, want %q", got, tc.want)
			}
			if _, ok := tc.env["REGISTRY_URL"]; ok {
				t.Error("relayCertHost wrote into the environment it was given")
			}
		})
	}
}

func TestStartRelayCertCheckIsWhatTheStatusReports(t *testing.T) {
	relaycert.SetGlobal(nil)
	t.Cleanup(func() { relaycert.SetGlobal(nil) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // nothing may be dialled from a test

	cfg := &config.Config{RegistryURL: "https://relay.example.com", Port: 18081}
	c := startRelayCertCheck(ctx, cfg, map[string]string{})

	if c.Delay != relaycert.New("x").Delay || c.Interval != relaycert.New("x").Interval {
		t.Errorf("delay/interval = %s/%s, want relaycert.New's", c.Delay, c.Interval)
	}
	st := relaycert.Current()
	if st.Host != "relay.example.com:443" || st.Level != relaycert.LevelUnknown {
		t.Fatalf("Current() = %+v, want relay.example.com:443, not checked yet", st)
	}
}
