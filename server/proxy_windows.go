//go:build windows

package main

import (
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// getWindowsProxy reads the Windows system proxy from registry and returns the
// proxy URL (e.g. "http://127.0.0.1:7892") or empty string if no proxy.
func getWindowsProxy() string {
	if v := os.Getenv("HTTP_PROXY"); v != "" {
		return v
	}
	if v := os.Getenv("HTTPS_PROXY"); v != "" {
		return v
	}

	k, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`,
		registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()

	enabled, _, err := k.GetIntegerValue("ProxyEnable")
	if err != nil || enabled == 0 {
		return ""
	}

	server, _, err := k.GetStringValue("ProxyServer")
	if err != nil || server == "" {
		return ""
	}

	return fmt.Sprintf("http://%s", server)
}

// ensureHTTPProxy reads the Windows system proxy from registry and sets
// HTTP_PROXY/HTTPS_PROXY env vars so all Go HTTP clients use the proxy.
func ensureHTTPProxy() {
	if os.Getenv("HTTP_PROXY") != "" || os.Getenv("HTTPS_PROXY") != "" {
		return
	}
	proxyURL := getWindowsProxy()
	if proxyURL == "" {
		return
	}
	os.Setenv("HTTP_PROXY", proxyURL)
	os.Setenv("HTTPS_PROXY", proxyURL)
	log.Printf("Windows proxy detected: %s (set HTTP_PROXY)", proxyURL)
}

// clearHTTPProxy is a no-op — we no longer set env vars.
func clearHTTPProxy() {}

// ensureRouteToHost adds a specific Windows route for the given host
// via the first working non-loopback gateway.
// This allows direct TCP connections to bypass a bad default route
// (e.g., USB tethering with no internet access).
func ensureRouteToHost(host string) {
	// Extract IP from host:port or URL
	ip := host
	if strings.Contains(ip, "://") {
		ip = strings.TrimPrefix(ip, "http://")
		ip = strings.TrimPrefix(ip, "https://")
	}
	if h, _, err := net.SplitHostPort(ip); err == nil {
		ip = h
	}
	if net.ParseIP(ip) == nil {
		return // skip hostnames, only handle IPs
	}

	// Find a suitable gateway.
	gw := findWLANGateway()
	if gw == "" {
		return
	}

	// Add route: route add <ip> mask 255.255.255.255 <gateway> metric 1
	cmd := exec.Command("route", "add", ip, "mask", "255.255.255.255", gw, "metric", "1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		log.Printf("route add %s via %s: %v (%s)", ip, gw, err, strings.TrimSpace(string(out)))
	} else {
		log.Printf("Added route: %s via %s", ip, gw)
	}
}

// findWLANGateway tries to find a WLAN/Ethernet gateway that's not a USB
// tethering (192.168.42.x) adapter.
func findWLANGateway() string {
	// Parse `route print 0.0.0.0` output to find default gateways
	out, err := exec.Command("route", "print", "0.0.0.0").CombinedOutput()
	if err != nil {
		return ""
	}

	lines := strings.Split(string(out), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "0.0.0.0") {
			continue
		}
		// Format: Network Destination  Netmask  Gateway  Interface  Metric
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		gateway := fields[2]

		// Skip USB tethering (192.168.42.x).
		if strings.HasPrefix(gateway, "192.168.42.") {
			continue
		}
		// Skip if gateway is 0.0.0.0 or on-link
		if gateway == "0.0.0.0" || gateway == "On-link" {
			continue
		}
		return gateway
	}
	return ""
}
