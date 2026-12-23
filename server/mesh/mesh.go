package mesh

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

// MTU inside the tunnel. 1280 is the IPv6 minimum and leaves room for
// WireGuard, UDP and the relay's framing on any path.
const MTU = 1280

// Suffix is the name suffix of hosts in the network: mac-mini.pb.
const Suffix = ".pb"

// Settings are what the owner chooses for this host.
type Settings struct {
	Enabled bool  `json:"enabled"`
	SSH     bool  `json:"ssh"`   // let the account's other hosts log in here
	Ports   []int `json:"ports"` // more local ports to open to them

	// Desktop: let the account's other hosts reach this computer's
	// RustDesk (远程桌面), while that plugin runs. See desktop.go.
	Desktop bool `json:"desktop"`

	// SSHAsked: the owner has been asked about SSH once (the desktop asks
	// on first run, `mesh up` asks on the terminal), so nobody has to go
	// looking for the switch, and the question does not come back.
	SSHAsked bool `json:"ssh_asked"`

	// DesktopAsked: the owner has been asked about 远程桌面 once (the
	// desktop asks on first run, as ToDesk does on install).
	DesktopAsked bool `json:"desktop_asked"`
}

// Options describe the host the network runs on.
type Options struct {
	NodeID      string
	Hostname    string
	OS          string
	StateDir    string // keys, known_hosts and the local socket live here
	Control     *Control
	ServicePort int    // rwc's own API port; always open to peers
	SOCKSAddr   string // local SOCKS5 proxy into the network; "" for none
	Logf        func(string, ...any)

	// Share also offers the network to one other local account: on a
	// server whose node runs as root, the account the AI runs as, so that
	// its ssh reaches the other hosts (a project's files are fetched from
	// the 主节点 that way). Nil for none.
	Share *Share

	// For tests.
	udpPort          int
	extraEndpoints   []netip.AddrPort
	noLocalEndpoints bool
}

// Share is a socket and a known_hosts of their own for another account, in
// Dir and owned by Uid:Gid.
type Share struct {
	Dir      string
	Uid, Gid int
}

// SocketPath is the shared socket's path.
func (s *Share) SocketPath() string { return filepath.Join(s.Dir, "mesh.sock") }

// KnownHostsPath is the shared known_hosts's path.
func (s *Share) KnownHostsPath() string { return filepath.Join(s.Dir, "known_hosts") }

// mkdir makes Dir, owned by the account.
func (s *Share) mkdir() error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	return chownTo(s.Dir, s.Uid, s.Gid)
}

// Mesh is this host's membership of the network while it is switched on.
type Mesh struct {
	opts Options
	keys *Keys
	myWG Key // our WireGuard public key

	conn *Conn
	dev  *device.Device
	tun  tun.Device
	net  *netstack.Net

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	regKick chan struct{}

	mu        sync.Mutex
	settings  Settings
	self      Self
	selfIP4   netip.Addr
	selfIP6   netip.Addr
	peers     []Peer
	byName    map[string]*Peer
	byIP      map[netip.Addr]*Peer
	wgPeers   map[Key]bool
	selfRole  string
	version   string
	state     string
	lastErr   string
	listeners map[service][]net.Listener
	sshd      *sshServer
	local     *localServer

	forwards   map[string]*desktopForward // other hosts' screens offered here, by node id
	setDesktop func(bool) error           // the Manager's switch, for the local socket
}

// Start brings the host into the network. It returns once the keys are
// loaded and the first registration is under way; the rest (registering,
// the tunnel, the map) happens in the background and shows in Status.
func Start(opts Options, settings Settings) (*Mesh, error) {
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	keys, err := LoadOrCreateKeys(opts.StateDir)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Mesh{opts: opts, keys: keys, myWG: keys.WG.Public(), ctx: ctx, cancel: cancel, settings: settings,
		regKick: make(chan struct{}, 1), byName: map[string]*Peer{}, byIP: map[netip.Addr]*Peer{},
		wgPeers: map[Key]bool{}, state: "starting", forwards: map[string]*desktopForward{}}
	c, err := newConn(keys, opts.Control, opts.NodeID, opts.udpPort, opts.Logf)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("open UDP socket: %w", err)
	}
	c.extraEndpoints, c.noLocalEndpoints = opts.extraEndpoints, opts.noLocalEndpoints
	c.onEndpoints = func([]netip.AddrPort) { m.kickRegister() }
	m.conn = c
	m.wg.Add(1)
	go func() { defer m.wg.Done(); m.run() }()
	return m, nil
}

// Close takes the host out of the network for now (shutdown or a
// settings change). Peers see it go offline; its address stays.
func (m *Mesh) Close() {
	m.cancel()
	m.conn.close()
	m.wg.Wait() // run has returned: nothing below is created any more
	m.mu.Lock()
	for _, ls := range m.listeners {
		for _, l := range ls {
			l.Close()
		}
	}
	m.listeners = nil
	m.closeForwardsLocked()
	local, dev := m.local, m.dev
	m.local, m.dev, m.net = nil, nil, nil
	m.mu.Unlock()
	if local != nil {
		local.close()
	}
	if dev != nil {
		dev.Close()
	}
}

func (m *Mesh) setState(state, errMsg string) {
	m.mu.Lock()
	m.state, m.lastErr = state, errMsg
	m.mu.Unlock()
	if errMsg != "" {
		m.opts.Logf("mesh: %s: %s", state, errMsg)
	}
}

func (m *Mesh) kickRegister() {
	select {
	case m.regKick <- struct{}{}:
	default:
	}
}

func (m *Mesh) sleep(d time.Duration) bool {
	select {
	case <-m.ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func (m *Mesh) registerRequest() RegisterRequest {
	m.mu.Lock()
	s := m.settings
	m.mu.Unlock()
	var eps []string
	for _, ap := range m.conn.Endpoints() {
		eps = append(eps, ap.String())
	}
	ports := []int{}
	if m.opts.ServicePort > 0 {
		ports = append(ports, m.opts.ServicePort)
	}
	ports = append(ports, s.Ports...)
	ports = append(ports, m.desktopPorts(s)...)
	return RegisterRequest{
		NodeID: m.opts.NodeID, WGKey: m.keys.WG.Public().String(), DiscoKey: m.keys.Disco.Public().String(),
		Hostname: m.opts.Hostname, OS: m.opts.OS, Endpoints: eps,
		SSHHostKey: m.keys.SSHHostLine(), SSH: s.SSH, Ports: ports,
	}
}

func (m *Mesh) run() {
	// 1. Register until the registry gives us an address.
	var self *Self
	backoff := 2 * time.Second
	for {
		ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
		s, err := m.opts.Control.Register(ctx, m.registerRequest())
		cancel()
		if err == nil {
			self = s
			break
		}
		if m.ctx.Err() != nil {
			return
		}
		m.setState("starting", "注册失败："+err.Error())
		if !m.sleep(backoff) {
			return
		}
		if backoff < time.Minute {
			backoff *= 2
		}
	}
	ip4, err1 := netip.ParseAddr(self.IP4)
	ip6, err2 := netip.ParseAddr(self.IP6)
	if err1 != nil || err2 != nil {
		m.setState("error", "registry gave a bad address: "+self.IP4+" "+self.IP6)
		return
	}
	m.mu.Lock()
	m.self, m.selfIP4, m.selfIP6 = *self, ip4, ip6
	m.mu.Unlock()

	// 2. The tunnel: a userspace TCP/IP stack holding our two addresses,
	// behind a WireGuard device whose packets go through Conn.
	tdev, tnet, err := netstack.CreateNetTUN([]netip.Addr{ip4, ip6}, nil, MTU)
	if err != nil {
		m.setState("error", "create network stack: "+err.Error())
		return
	}
	logger := &device.Logger{Verbosef: func(f string, a ...any) { debugf(m.opts.NodeID+" wg: "+f, a...) },
		Errorf: func(f string, a ...any) { m.opts.Logf("wireguard: "+f, a...) }}
	dev := device.NewDevice(tdev, m.conn, logger)
	if err := dev.IpcSet("private_key=" + hex.EncodeToString(m.keys.WG[:]) + "\n"); err != nil {
		m.setState("error", "configure WireGuard: "+err.Error())
		return
	}
	if err := dev.Up(); err != nil {
		m.setState("error", "start WireGuard: "+err.Error())
		return
	}
	m.mu.Lock()
	m.tun, m.net, m.dev = tdev, tnet, dev
	m.mu.Unlock()
	m.conn.start()
	m.startServices()
	if m.opts.SOCKSAddr != "" || m.opts.StateDir != "" {
		m.startLocal()
	}
	m.setState("running", "")
	m.opts.Logf("mesh: %s is %s / %s", self.Name+Suffix, self.IP4, self.IP6)

	m.wg.Add(1)
	go func() { defer m.wg.Done(); m.reregisterLoop() }()

	// 3. Follow the network map.
	backoff = 2 * time.Second
	for m.ctx.Err() == nil {
		m.mu.Lock()
		since := m.version
		m.mu.Unlock()
		ctx, cancel := context.WithTimeout(m.ctx, 40*time.Second)
		nm, err := m.opts.Control.Map(ctx, m.opts.NodeID, since, 25*time.Second)
		cancel()
		if err != nil {
			if m.ctx.Err() != nil {
				return
			}
			m.setState("running", "读取网络地图失败："+err.Error())
			if !m.sleep(backoff) {
				return
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = 2 * time.Second
		if nm != nil {
			m.applyMap(nm)
		}
	}
}

// reregisterLoop tells the registry when our reachable addresses or
// settings change.
func (m *Mesh) reregisterLoop() {
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-m.regKick:
		}
		// Let a burst of changes settle into one registration.
		if !m.sleep(500 * time.Millisecond) {
			return
		}
		select {
		case <-m.regKick:
		default:
		}
		ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
		_, err := m.opts.Control.Register(ctx, m.registerRequest())
		cancel()
		if err != nil && m.ctx.Err() == nil {
			m.opts.Logf("mesh: re-register: %v", err)
			m.sleep(5 * time.Second)
			m.kickRegister()
		}
	}
}

func (m *Mesh) applyMap(nm *NetMap) {
	var b strings.Builder
	seen := map[Key]bool{}
	for _, p := range nm.Peers {
		wg, err := ParseKey(p.WGKey)
		if err != nil {
			continue
		}
		ip4, err4 := netip.ParseAddr(p.IP4)
		ip6, err6 := netip.ParseAddr(p.IP6)
		if err4 != nil || err6 != nil {
			continue
		}
		seen[wg] = true
		hexKey := hex.EncodeToString(wg[:])
		// Of each pair, only the host with the lower key keeps the session up
		// on its own. If both did, their first handshakes would cross and
		// cancel each other out, and the next try is 5 s later. The other
		// host still starts a handshake whenever it has something to send.
		keepalive := 0
		if bytes.Compare(m.myWG[:], wg[:]) < 0 {
			keepalive = 25
		}
		fmt.Fprintf(&b, "public_key=%s\nreplace_allowed_ips=true\nallowed_ip=%s/32\nallowed_ip=%s/128\nendpoint=%s\npersistent_keepalive_interval=%d\n",
			hexKey, ip4, ip6, wg.String(), keepalive)
	}
	m.mu.Lock()
	for k := range m.wgPeers {
		if !seen[k] {
			fmt.Fprintf(&b, "public_key=%s\nremove=true\n", hex.EncodeToString(k[:]))
		}
	}
	m.wgPeers = seen
	dev := m.dev
	m.mu.Unlock()

	// Paths first, so WireGuard's first packets to a new peer have a way out.
	m.conn.setPeers(nm.Peers)
	if b.Len() > 0 && dev != nil {
		if err := dev.IpcSet(b.String()); err != nil {
			m.opts.Logf("mesh: apply map: %v", err)
		}
	}

	byName := map[string]*Peer{}
	byIP := map[netip.Addr]*Peer{}
	peers := append([]Peer(nil), nm.Peers...)
	for i := range peers {
		p := &peers[i]
		byName[strings.ToLower(p.Name)] = p
		if a, err := netip.ParseAddr(p.IP4); err == nil {
			byIP[a] = p
		}
		if a, err := netip.ParseAddr(p.IP6); err == nil {
			byIP[a] = p
		}
	}
	m.mu.Lock()
	m.peers, m.byName, m.byIP, m.version = peers, byName, byIP, nm.Version
	if nm.Self != nil {
		m.selfRole = nm.Self.Role
	}
	if m.state == "running" {
		m.lastErr = ""
	}
	m.mu.Unlock()
	if err := m.writeKnownHosts(); err != nil {
		m.opts.Logf("mesh: known_hosts: %v", err)
	}
}

// ── reaching other hosts ──

// ErrNoSuchHost: the name or address is not a host of this network.
var ErrNoSuchHost = errors.New("没有这台主机")

// Resolve finds a host by name (mac-mini, mac-mini.pb) or mesh address.
// self reports that it is this host.
func (m *Mesh) Resolve(host string) (addr netip.Addr, peer *Peer, self bool, err error) {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	h = strings.TrimSuffix(h, Suffix)
	h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.selfIP4.IsValid() {
		return netip.Addr{}, nil, false, errors.New("主机互联还没连上")
	}
	if a, perr := netip.ParseAddr(h); perr == nil {
		a = a.Unmap()
		if a == m.selfIP4 || a == m.selfIP6 {
			return a, nil, true, nil
		}
		if p := m.byIP[a]; p != nil {
			cp := *p
			return a, &cp, false, nil
		}
		return netip.Addr{}, nil, false, ErrNoSuchHost
	}
	if h == strings.ToLower(m.self.Name) || h == "localhost" {
		return m.selfIP4, nil, true, nil
	}
	if p := m.byName[h]; p != nil {
		a, _ := netip.ParseAddr(p.IP4)
		cp := *p
		return a, &cp, false, nil
	}
	return netip.Addr{}, nil, false, ErrNoSuchHost
}

// HostKeyFor returns the SSH host key a host published in the network
// map (this host's own key for itself), and whether it runs Windows.
func (m *Mesh) HostKeyFor(host string) (ssh.PublicKey, bool, error) {
	_, peer, self, err := m.Resolve(host)
	if err != nil {
		return nil, false, err
	}
	if self {
		m.mu.Lock()
		on := m.settings.SSH
		m.mu.Unlock()
		if !on {
			return nil, false, errors.New("这台电脑没有允许 SSH 登录")
		}
		s, err := m.keys.SSHSigner()
		if err != nil {
			return nil, false, err
		}
		return s.PublicKey(), m.opts.OS == "windows", nil
	}
	if !peer.SSH || peer.SSHHostKey == "" {
		return nil, false, fmt.Errorf("%s 没有允许 SSH 登录", peer.Name+Suffix)
	}
	pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(peer.SSHHostKey))
	if err != nil {
		return nil, false, fmt.Errorf("%s 的主机密钥有误: %w", peer.Name+Suffix, err)
	}
	return pk, peer.OS == "windows", nil
}

// Dial opens a TCP connection to a port on another host of the network
// (or on this one).
func (m *Mesh) Dial(ctx context.Context, host string, port int) (net.Conn, error) {
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("bad port %d", port)
	}
	addr, _, self, err := m.Resolve(host)
	if err != nil {
		return nil, err
	}
	if self {
		return m.dialSelf(ctx, port)
	}
	m.mu.Lock()
	tnet := m.net
	m.mu.Unlock()
	if tnet == nil {
		return nil, errors.New("主机互联还没连上")
	}
	return tnet.DialContextTCPAddrPort(ctx, netip.AddrPortFrom(addr, uint16(port)))
}

// dialSelf reaches this host's own services the way a peer would.
func (m *Mesh) dialSelf(ctx context.Context, port int) (net.Conn, error) {
	m.mu.Lock()
	sshd := m.sshd
	open := m.openPortsLocked()
	selfPeer := Peer{NodeID: m.opts.NodeID, Name: m.self.Name, IP4: m.self.IP4, IP6: m.self.IP6}
	m.mu.Unlock()
	if port == 22 && sshd != nil {
		a, b := net.Pipe()
		go sshd.serve(b, &selfPeer)
		return a, nil
	}
	for _, p := range open {
		if p == port {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		}
	}
	return nil, fmt.Errorf("本机没有开放 %d 端口", port)
}

// ── services offered to the other hosts ──

// openPortsLocked lists the ports forwarded to 127.0.0.1. Port 22 is only
// forwarded (to the system's own sshd) when the built-in SSH server is off.
// With 远程桌面 allowed, the system's screen sharing ports are among them.
func (m *Mesh) openPortsLocked() []int {
	seen := map[int]bool{}
	var ports []int
	add := func(p int) {
		if p > 0 && p < 65536 && !seen[p] && (p != 22 || !m.settings.SSH) {
			seen[p] = true
			ports = append(ports, p)
		}
	}
	add(m.opts.ServicePort)
	for _, p := range m.settings.Ports {
		add(p)
	}
	for _, p := range m.desktopPorts(m.settings) {
		add(p)
	}
	return ports
}

// service is one thing offered on our mesh addresses: the built-in SSH
// server, or a forward to 127.0.0.1.
type service struct {
	port int
	ssh  bool
}

// startServices listens on our mesh addresses: the built-in SSH server on
// 22 (when allowed) and a forward to 127.0.0.1 for each open port.
// Connections only ever come from the account's hosts: WireGuard drops
// anything not from a peer's own address.
//
// On a settings change only what changed is opened or closed. A listener
// closed while a connection on its port is still open (the SSH session
// that switched 远程桌面 on, say) leaves the port taken in the network
// stack, so listening again failed with "port is in use" and the port
// stayed shut until the node restarted (2026-11-19).
func (m *Mesh) startServices() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.net == nil {
		return
	}
	want := map[service]bool{}
	if m.settings.SSH {
		if m.sshd == nil {
			srv, err := newSSHServer(m.keys, m.opts.Logf)
			if err != nil {
				m.opts.Logf("mesh: ssh server: %v", err)
			} else {
				m.sshd = srv
			}
		}
		if m.sshd != nil {
			want[service{port: 22, ssh: true}] = true
		}
	} else {
		m.sshd = nil
	}
	for _, port := range m.openPortsLocked() {
		want[service{port: port}] = true
	}
	for s, ls := range m.listeners {
		if !want[s] {
			for _, l := range ls {
				l.Close()
			}
			delete(m.listeners, s)
		}
	}
	if m.listeners == nil {
		m.listeners = map[service][]net.Listener{}
	}
	for s := range want {
		if _, ok := m.listeners[s]; ok {
			continue
		}
		if s.ssh {
			srv := m.sshd
			m.listenLocked(s, func(c net.Conn, p *Peer) { srv.serve(c, p) })
		} else {
			port := s.port
			m.listenLocked(s, func(c net.Conn, _ *Peer) { forwardLocal(c, port) })
		}
	}
}

// listenLocked listens for s on our addresses. When none could be had, s
// is left out, so the next settings change tries again.
func (m *Mesh) listenLocked(s service, handle func(net.Conn, *Peer)) {
	for _, ip := range []netip.Addr{m.selfIP4, m.selfIP6} {
		l, err := m.net.ListenTCPAddrPort(netip.AddrPortFrom(ip, uint16(s.port)))
		if err != nil {
			m.opts.Logf("mesh: listen %s:%d: %v", ip, s.port, err)
			continue
		}
		m.listeners[s] = append(m.listeners[s], l)
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				p := m.peerFor(c.RemoteAddr())
				if p == nil {
					c.Close()
					continue
				}
				go handle(c, p)
			}
		}()
	}
}

func (m *Mesh) peerFor(a net.Addr) *Peer {
	ta, ok := a.(*net.TCPAddr)
	if !ok {
		return nil
	}
	ip, ok := netip.AddrFromSlice(ta.IP)
	if !ok {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.byIP[ip.Unmap()]; p != nil {
		cp := *p
		return &cp
	}
	return nil
}

func forwardLocal(c net.Conn, port int) {
	defer c.Close()
	local, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 10*time.Second)
	if err != nil {
		return
	}
	defer local.Close()
	pipe(c, local)
}

// pipe copies both ways until both directions are done.
func pipe(a, b net.Conn) {
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		} else {
			_ = dst.Close()
		}
		done <- struct{}{}
	}
	go cp(a, b)
	go cp(b, a)
	<-done
	<-done
}

// UpdateSettings applies new SSH and port choices without leaving the
// network.
func (m *Mesh) UpdateSettings(s Settings) {
	m.mu.Lock()
	m.settings = s
	m.mu.Unlock()
	m.startServices()
	m.kickRegister()
}

// ── status ──

// PeerStatus is one other host as this host sees it.
type PeerStatus struct {
	NodeID        string    `json:"node_id"`
	Name          string    `json:"name"`
	IP4           string    `json:"ip4"`
	IP6           string    `json:"ip6"`
	OS            string    `json:"os"`
	Online        bool      `json:"online"`
	SSH           bool      `json:"ssh"`
	Desktop       string    `json:"desktop"` // rustdesk when it offers its screen, else ""
	Role          string    `json:"role"`    // primary (主节点) or secondary (子节点)
	Path          string    `json:"path"`    // "direct", "relay" or ""
	Addr          string    `json:"addr,omitempty"`
	LatencyMs     float64   `json:"latency_ms,omitempty"`
	LastHandshake time.Time `json:"last_handshake,omitempty"`
	RxBytes       int64     `json:"rx_bytes"`
	TxBytes       int64     `json:"tx_bytes"`
}

// Status is the state of this host's membership.
type Status struct {
	State     string       `json:"state"` // off, starting, running, error
	Error     string       `json:"error,omitempty"`
	NodeID    string       `json:"node_id,omitempty"`
	Role      string       `json:"role,omitempty"` // this host: primary or secondary
	Name      string       `json:"name,omitempty"`
	IP4       string       `json:"ip4,omitempty"`
	IP6       string       `json:"ip6,omitempty"`
	Relay     bool         `json:"relay"`
	RelayErr  string       `json:"relay_error,omitempty"`
	Endpoints []string     `json:"endpoints"`
	Settings  Settings     `json:"settings"`
	Peers     []PeerStatus `json:"peers"`
}

func (m *Mesh) Status() Status {
	m.mu.Lock()
	st := Status{State: m.state, Error: m.lastErr, Settings: m.settings, NodeID: m.opts.NodeID, Role: m.selfRole}
	if m.self.Name != "" {
		st.Name, st.IP4, st.IP6 = m.self.Name+Suffix, m.self.IP4, m.self.IP6
	}
	peers := append([]Peer(nil), m.peers...)
	dev := m.dev
	m.mu.Unlock()

	st.Relay, st.RelayErr = m.conn.relayUp()
	st.Endpoints = []string{}
	for _, ap := range m.conn.Endpoints() {
		st.Endpoints = append(st.Endpoints, ap.String())
	}
	stats := map[string]wgPeerStats{}
	if dev != nil {
		stats = readWGStats(dev)
	}
	st.Peers = []PeerStatus{}
	for _, p := range peers {
		ps := PeerStatus{NodeID: p.NodeID, Name: p.Name + Suffix, IP4: p.IP4, IP6: p.IP6, OS: p.OS, Online: p.Online, SSH: p.SSH, Desktop: peerDesktop(&p), Role: p.Role}
		if wg, err := ParseKey(p.WGKey); err == nil {
			path := m.conn.path(wg)
			s := stats[hex.EncodeToString(wg[:])]
			ps.LastHandshake, ps.RxBytes, ps.TxBytes = s.handshake, s.rx, s.tx
			switch {
			case path.Direct:
				ps.Path, ps.Addr = "direct", path.Addr
				ps.LatencyMs = float64(path.Latency.Microseconds()) / 1000
			case p.Online && st.Relay:
				ps.Path = "relay"
			}
		}
		st.Peers = append(st.Peers, ps)
	}
	sort.Slice(st.Peers, func(i, j int) bool { return st.Peers[i].Name < st.Peers[j].Name })
	return st
}

type wgPeerStats struct {
	handshake time.Time
	rx, tx    int64
}

func readWGStats(dev *device.Device) map[string]wgPeerStats {
	out := map[string]wgPeerStats{}
	conf, err := dev.IpcGet()
	if err != nil {
		return out
	}
	var cur string
	sc := bufio.NewScanner(strings.NewReader(conf))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		switch k {
		case "public_key":
			cur = v
		case "last_handshake_time_sec":
			if n, _ := strconv.ParseInt(v, 10, 64); n > 0 && cur != "" {
				s := out[cur]
				s.handshake = time.Unix(n, 0)
				out[cur] = s
			}
		case "rx_bytes", "tx_bytes":
			n, _ := strconv.ParseInt(v, 10, 64)
			s := out[cur]
			if k == "rx_bytes" {
				s.rx = n
			} else {
				s.tx = n
			}
			out[cur] = s
		}
	}
	return out
}

// Peers returns the other hosts of the network.
func (m *Mesh) Peers() []Peer {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Peer(nil), m.peers...)
}

// SelfInfo returns this host's name and addresses once registered.
func (m *Mesh) SelfInfo() Self {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.self
}

// KnownHostsPath is where the peers' SSH host keys are written for ssh.
func (m *Mesh) KnownHostsPath() string { return filepath.Join(m.opts.StateDir, "known_hosts") }

// SocketPath is the local socket `rwc-server nc` connects through.
func (m *Mesh) SocketPath() string { return SocketPathFor(m.opts.StateDir) }

func (m *Mesh) writeKnownHosts() error {
	if m.opts.StateDir == "" {
		return nil
	}
	peers := m.Peers()
	self := m.SelfInfo()
	var b strings.Builder
	b.WriteString("# Written by rwc (主机互联). Each host's key comes from the account's network map.\n")
	line := func(name, ip4, ip6, key string) {
		if key == "" {
			return
		}
		fmt.Fprintf(&b, "%s%s,%s,%s,%s %s\n", name, Suffix, name, ip4, ip6, key)
	}
	line(self.Name, self.IP4, self.IP6, m.keys.SSHHostLine())
	for _, p := range peers {
		line(p.Name, p.IP4, p.IP6, p.SSHHostKey)
	}
	if err := os.MkdirAll(m.opts.StateDir, 0o700); err != nil {
		return err
	}
	tmp := m.KnownHostsPath() + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, m.KnownHostsPath()); err != nil {
		return err
	}
	if s := m.opts.Share; s != nil {
		if err := s.mkdir(); err != nil {
			return err
		}
		tmp := s.KnownHostsPath() + ".tmp"
		if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
			return err
		}
		if err := chownTo(tmp, s.Uid, s.Gid); err != nil {
			return err
		}
		return os.Rename(tmp, s.KnownHostsPath())
	}
	return nil
}
