package main

import "testing"

// Everything a phone does against its node away from home goes through this
// relay; a path missing here is a feature that only works on home Wi-Fi.
func TestRelayForwardsNodePaths(t *testing.T) {
	for _, p := range []string{
		"/api/photos", "/api/photos/resumable/abc", "/api/albums/1",
		"/api/devices/register", "/api/system/status", "/api/network/status",
		"/api/config", "/qr.png",
		"/api/recordings", "/api/recordings/upload/init",
		"/api/recordings/abc/file", "/api/recordings/upload/abc/complete",
		"/api/calendar/manifest", "/api/calendar/items",
		"/api/contacts/manifest", "/api/contacts/items",
		"/api/documents", "/api/documents/12/file", "/api/documents/folders",
		"/api/materials", "/api/materials/12/play",
		"/api/wiki", "/api/wiki/some-page",
		"/api/x", "/api/x/timeline/enabled",
	} {
		if !isRemoteBackupProxyPath(p) {
			t.Errorf("%s is not relayed", p)
		}
	}
}

// The registry's own API must not be swallowed by the relay.
func TestRelayLeavesRegistryPathsAlone(t *testing.T) {
	for _, p := range []string{
		"/api/auth/login", "/api/servers", "/api/nodes/x/invites", "/health",
		"/api/p2p/offer", "/api/recordingsx", "/api/photosx",
		"/api/calendarx", "/api/contactsx",
		"/api/documentsx", "/api/materialsx", "/api/wikix", "/api/xyz",
	} {
		if isRemoteBackupProxyPath(p) {
			t.Errorf("%s was relayed", p)
		}
	}
}
