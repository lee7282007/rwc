package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The node tells relayed requests from direct ones by X-Forwarded-For, and
// requires a credential on every relayed one. If the relay ever forwarded a
// request without it, anyone on the internet would be treated as a phone on
// the owner's Wi-Fi — so it must be there whatever the caller sends.
func TestRelayAlwaysMarksForwardedRequests(t *testing.T) {
	var seen []string
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("X-Forwarded-For"))
	}))
	defer node.Close()
	proxy := newRemoteBackupProxy(node.URL)

	for name, sent := range map[string][]string{
		"no header":    nil,
		"empty header": {""},
		"forged value": {"10.0.0.2"},
	} {
		seen = nil
		req := httptest.NewRequest(http.MethodGet, "/api/devices", nil)
		req.RemoteAddr = "198.51.100.9:4431"
		if sent != nil {
			req.Header["X-Forwarded-For"] = sent
		}
		proxy.ServeHTTP(httptest.NewRecorder(), req)
		if len(seen) != 1 || seen[0] == "" {
			t.Errorf("%s: node saw X-Forwarded-For %q, want it set", name, seen)
		}
	}
}
