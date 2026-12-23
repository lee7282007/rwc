package util

import (
	"net"
	"strings"
)

// virtualIfaceNames contains substrings that identify virtual adapters.
var virtualIfaceNames = []string{
	"tap", "tun", "vethernet", "docker", "br-", "vbox", "vmnet",
	"virbr", "outline", "cfw", "wsl",
}

// isVirtualIface checks if an interface name looks like a virtual adapter.
func isVirtualIface(name string) bool {
	lower := strings.ToLower(name)
	for _, v := range virtualIfaceNames {
		if strings.Contains(lower, v) {
			return true
		}
	}
	return false
}

// getActiveIPs returns IPv4 addresses from interfaces that are up and running,
// skipping loopback and virtual adapters.
func getActiveIPs() []string {
	var ips []string
	ifaces, err := net.Interfaces()
	if err != nil {
		return ips
	}
	for _, iface := range ifaces {
		// Skip down, loopback, and virtual interfaces
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		if iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if isVirtualIface(iface.Name) {
			continue
		}

		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() {
				continue
			}
			ips = append(ips, ip4.String())
		}
	}
	return ips
}

// GetLocalIPs returns all non-loopback IPv4 addresses (including virtual adapters).
func GetLocalIPs() []string {
	var ips []string
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ips
	}
	for _, addr := range addrs {
		if ipNet, ok := addr.(*net.IPNet); ok && !ipNet.IP.IsLoopback() && ipNet.IP.To4() != nil {
			ips = append(ips, ipNet.IP.String())
		}
	}
	return ips
}

// GetLANIP returns the best LAN IP from active, non-virtual interfaces.
// Prefers 192.168.x.x > 172.16-31.x.x > 10.x.x.x > any other.
func GetLANIP() string {
	ips := getActiveIPs()
	if len(ips) == 0 {
		return ""
	}

	// Score IPs: prefer common home/office LAN ranges
	best := ""
	bestScore := -1
	for _, ipStr := range ips {
		ip := net.ParseIP(ipStr)
		if ip == nil {
			continue
		}
		ip4 := ip.To4()
		score := 0
		switch {
		case ip4[0] == 192 && ip4[1] == 168:
			score = 3 // Most common home LAN
		case ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31:
			score = 2 // Enterprise LAN
		case ip4[0] == 10:
			score = 1 // Large private network
		default:
			score = 0
		}
		if score > bestScore {
			best = ipStr
			bestScore = score
		}
	}
	if best != "" {
		return best
	}
	return ips[0]
}

// GetPreferredIP returns the best address for direct same-network access.
func GetPreferredIP() string {
	if ip := GetLANIP(); ip != "" {
		return ip
	}
	return "127.0.0.1"
}
